package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/anemos-labs/sleipnir/internal/core"
	"github.com/anemos-labs/sleipnir/internal/cost"
	"github.com/anemos-labs/sleipnir/internal/events"
	"github.com/anemos-labs/sleipnir/internal/rl"
	"github.com/anemos-labs/sleipnir/internal/rl/adv"
	"github.com/anemos-labs/sleipnir/internal/rl/env"
	"github.com/anemos-labs/sleipnir/internal/rl/export"
	"github.com/anemos-labs/sleipnir/internal/rl/redact"
	"github.com/anemos-labs/sleipnir/internal/rl/reward"
	"github.com/anemos-labs/sleipnir/internal/rl/traj"
	"github.com/anemos-labs/sleipnir/internal/tools"
)

// init registers the reinforcement-learning command group with the CLI dispatcher.
func init() { extraCommands["rl"] = cmdRL }

const rlUsage = `usage: sleipnir rl <command> [flags] [args]

The harness is an RL environment: it runs a policy on tasks, verifies the result
in a clean checkout, scores it, and writes trainer-ready data (docs/TRAINING-DATA.md).

  taskgen    make tasks from git history, compose multi-part tasks, generate recall tasks or mutations
  tasks      validate, filter, split and check task files
  rollout    run G samples per task with a policy and write a run directory
  branch     continue a finished long rollout from its savepoints, K times each
  eval       run held-out tasks and report pass@k, cost and protocol quality
  serve      HTTP rollout server for a trainer
  reward     re-score a run directory with different reward weights
  reverify   verify finished rollouts again (final patch, savepoints) with the tasks as they are now
  report     what runs measured: pass rate with its interval, cost, cache hits, friction (table, markdown, json)
  compare    two runs or saved reports over the tasks both ran, with paired intervals and pass/fail gates
  export     write trainer-ready data: steps, tokens, groups, sft, dpo, kto, atif, canonical
  expand     turn a deduplicated canonical export back into inline form
  verify     replay every recorded prompt and check it against its wire hash
  show       summarise a run directory, or one episode of it

Run "sleipnir rl <command> -h" for a command's flags.
`

var rlCommands = map[string]func(context.Context, []string, io.Writer, io.Writer) error{
	"export": rlExport,
	"expand": rlExpand,
	"verify": rlVerify,
	"reward": rlReward,
	"show":   rlShow,
}

// cmdRL dispatches registered RL subcommands, prints requested help, and reports missing or
// unknown commands with usage.
func cmdRL(ctx context.Context, args []string) error {
	if len(args) == 0 {
		printHelp(os.Stderr, rlUsage)
		return errors.New("rl: a command is required")
	}
	switch args[0] {
	case "help", "-h", "--help":
		printHelp(os.Stdout, rlUsage)
		return nil
	}
	fn, ok := rlCommands[args[0]]
	if !ok {
		printHelp(os.Stderr, rlUsage)
		return fmt.Errorf("rl: unknown command %q", args[0])
	}
	return fn(ctx, args[1:], os.Stdout, os.Stderr)
}

// newFlags makes a flag set that reports errors instead of exiting, so the
// commands can be driven from tests.
func newFlags(name string, stderr io.Writer, usage string) *flag.FlagSet {
	fs := newFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		printHelp(stderr, fmt.Sprintf("usage: sleipnir %s\n\nflags:\n", usage))
		printFlags(fs)
	}
	return fs
}

// splitList splits comma-separated values, trims whitespace, and discards empty entries.
func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

// ---- rl export ----

func rlExport(_ context.Context, args []string, stdout, stderr io.Writer) error {
	fs := newFlags("rl export", stderr, "rl export [flags] RUN_DIR...")
	format := fs.String("format", "steps", "steps | tokens | groups | sft | dpo | kto | atif | canonical")
	out := fs.String("o", "", "output file (default: stdout)")
	statsPath := fs.String("stats", "", "also write the export statistics as JSON to this file")
	method := fs.String("advantage", "", "grpo | rloo | broadcast | anchor | none (default: grpo for steps, tokens and groups; none for the rest)")
	groupBy := fs.String("group-by", adv.GroupByTaskPolicy, "advantage baseline group: task | task+policy | group")
	roles := fs.String("roles", "", "comma-separated roles to keep (worker: the main agent and writing child agents, readonly: read-only child agents, compactor); empty keeps all")
	minReward := fs.Float64("min-reward", 0, "sft, dpo and kto: smallest episode reward that counts as a positive example")
	topK := fs.Int("top-k", 0, "sft: keep the K best episodes per task (0 keeps all that qualify); with --select best, per group (0 means 1)")
	selectEp := fs.String("select", export.SelectAll, "sft: all (every verified episode, --top-k by reward) | best (the best verified episode of each group by the best-of-n ranking)")
	sftPrefix := fs.String("sft-prefix", "", "sft: best also exports each failed episode up to its best-scoring savepoint (--score-savepoints runs); empty: verified episodes only")
	pair := fs.String("pair", export.PairReward, "dpo: reward (best vs worst reward) | best-worst (rank 1 vs rank last of each group; rank 1 verified and strictly better)")
	pairUnverified := fs.Bool("pair-unverified", false, "dpo with --pair best-worst: also pair a group none of whose episodes passed, rank 1 being the best by verifier score (long tasks, the siblings of a branch point)")
	keepFlagged := fs.Bool("keep-flagged", false, "export episodes with hard flags too (infra errors, truncation, reward hacking, ...)")
	keepFlat := fs.Bool("keep-flat", false, "keep groups whose rewards are all equal (they carry no learning signal)")
	keepWeak := fs.Bool("keep-weak", false, "keep episodes with no verifier verdict in the training formats")
	teacher := fs.String("teacher", "", "comma-separated non-policy models whose completions may be trained on (sft, dpo, kto); others are skipped")
	licenses := fs.String("licenses", "", "comma-separated SPDX ids an episode's repository may carry (empty allows any)")
	inline := fs.Bool("inline", false, "canonical: embed the full prompt in every step instead of a segment table")
	table := fs.String("table", "", "canonical: write the segment table to this file instead of the head of the output")
	reasoning := fs.String("reasoning", "drop", "reasoning in completions: drop | field | keep")
	maxPrompt := fs.Int("max-prompt-tokens", 0, "drop steps whose prompt is longer (0: no limit)")
	maxSample := fs.Int("max-sample-tokens", 0, "drop steps whose prompt plus completion is longer, e.g. the trainer's maximum sequence length (0: no limit)")
	maxDropRate := fs.Float64("max-drop-rate", 1, "fail, removing the -o file, when the length limits drop more than this share (0 to 1) of any role's steps; 1 never fails")
	var drops, excludes, roleTeachers multiFlag
	fs.Var(&drops, "drop", "drop rule for the training formats, repeatable: a preset (ds-frontend: the steps a deepseek model wrote doing front-end work) or conditions such as 'name=N;models=GLOB,...;roles=R,...;edits-ui', also tags, task-ids and providers (docs/TRAINING-DATA.md)")
	fs.Var(&excludes, "exclude", "file of rollouts to leave out of every format, one per line (a sample directory, or its path from the run directory's parent or from the run directory, e.g. job/task/3), repeatable")
	fs.Var(&roleTeachers, "role-teacher", "ROLE=MODEL[,MODEL...]: steps of that role, and the compactor calls of its agents, may only come from these models (globs), trainable or not; repeatable")
	tasksFile := fs.String("tasks", "", "tasks file whose tags are given to episodes that recorded none (older runs); without it, each rollout's task.json")
	maxSamples := fs.Int("max-samples", 0, "stop after this many records (0: no limit)")
	split := fs.String("split", "", "assign whole repositories to splits, e.g. train:0.9,val:0.1")
	seed := fs.Int64("seed", 0, "salt of the split assignment")
	pack := fs.Bool("pack", false, "tokens and sft: pack an agent's segment into one sequence when its token traces chain")
	systemRole := fs.String("system-role", "", "wire role of the system prompt (default: system)")
	noRedact := fs.Bool("no-redact", false, "do not redact secrets and personal data (only for data that never leaves your machine)")
	salt := fs.String("redact-salt", "", "salt of the redaction tokens; equal secrets get equal tokens per salt (default: a random salt made once and kept in <state>/redact-salt)")
	paths, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(paths) == 0 {
		return usageError(fs, "rl export: pass one or more run directories (the --out of rl rollout)")
	}
	f := export.Format(*format)
	if !validFormat(f) {
		return fmt.Errorf("rl export: unknown format %q (want %s)", *format, formatNames())
	}
	if err := oneOf("reasoning", *reasoning, "drop", "field", "keep"); err != nil {
		return fmt.Errorf("rl export: %w", err)
	}
	if *maxDropRate < 0 || *maxDropRate > 1 || *maxDropRate != *maxDropRate {
		return fmt.Errorf("rl export: --max-drop-rate must be a share between 0 and 1, not %v", *maxDropRate)
	}
	var rules []export.DropRule
	for _, d := range drops {
		r, err := export.ParseDropRule(d)
		if err != nil {
			return fmt.Errorf("rl export: --drop: %w", err)
		}
		rules = append(rules, r...)
	}
	teachers, err := parseRoleTeachers(roleTeachers)
	if err != nil {
		return fmt.Errorf("rl export: %w", err)
	}
	ex, err := readExclusions(excludes)
	if err != nil {
		return fmt.Errorf("rl export: %w", err)
	}

	samples, err := findSamples(paths)
	if err != nil {
		return fmt.Errorf("rl export: %w", err)
	}
	if _, err := joinTaskTags(samples, *tasksFile); err != nil {
		return fmt.Errorf("rl export: --tasks: %w", err)
	}
	cache := newRunCache(4)
	srcs := make([]export.Source, len(samples))
	for i, s := range samples {
		srcs[i] = export.Source{Episode: s.Episode, Prompts: prompts{dir: s.Dir, cache: cache}, Excluded: ex.match(s)}
	}
	if miss := ex.unmatched(); len(miss) > 0 {
		fmt.Fprintf(stderr, "rl export: warning: %d --exclude entries match no rollout here, e.g. %s\n", len(miss), miss[0])
	}

	o := export.DefaultOptions(f)
	o.Roles = splitList(*roles)
	o.MinReward, o.TopK = *minReward, *topK
	o.Select, o.Pair, o.SFTPrefix, o.PairUnverified = *selectEp, *pair, *sftPrefix, *pairUnverified
	o.DropFlagged = !*keepFlagged
	o.KeepFlat, o.KeepWeak = *keepFlat, *keepWeak
	o.TeacherOK = splitList(*teacher)
	o.Licenses = splitList(*licenses)
	o.Inline = *inline
	o.Reasoning = *reasoning
	o.MaxPromptTokens, o.MaxSamples = *maxPrompt, *maxSamples
	o.MaxSampleTokens = *maxSample
	o.Drop, o.RoleTeachers = rules, teachers
	o.Split, o.Seed = *split, *seed
	o.PackSegments = *pack
	o.Wire.SystemRole = *systemRole

	m := strings.ToLower(strings.TrimSpace(*method))
	if m == "" {
		m = adv.MethodNone
		if f == export.FormatSteps || f == export.FormatTokens || f == export.FormatGroups {
			m = adv.MethodGRPO
		}
	}
	if m != adv.MethodNone {
		spec, err := adv.SpecFor(m)
		if err != nil {
			return fmt.Errorf("rl export: %w", err)
		}
		spec.GroupBy = *groupBy
		o.Advantage = adv.GRPOFunc(spec)
	}
	if !*noRedact {
		if *salt == "" {
			// without a salt a token is the hash of the secret alone: whoever guesses an email confirms it by hashing it, and
			// tokens join across everyone's exports. The person's own salt keeps their exports reproducible and others out.
			s, err := defaultRedactSalt(stateDir(userHome()))
			if err != nil {
				return fmt.Errorf("rl export: the redaction salt: %w (give one with --redact-salt)", err)
			}
			*salt = s
		}
		rc := redact.Config{Salt: *salt}
		if err := rc.Validate(); err != nil {
			return fmt.Errorf("rl export: %w", err)
		}
		o.Redactor = redact.New(rc)
	}

	w, closeOut, err := openOutput(*out, stdout)
	if err != nil {
		return fmt.Errorf("rl export: %w", err)
	}
	var tableClose func(bool) error
	if *table != "" {
		var tw io.Writer
		tw, tableClose, err = openOutput(*table, nil)
		if err != nil {
			closeOut(false)
			return fmt.Errorf("rl export: %w", err)
		}
		o.Table = tw
	}
	st, err := export.Export(w, srcs, o)
	// Too many steps dropped for length fails the export: the data would not be
	// what the trainer is expected to see. Its files are removed like a failed one's.
	var rateErr error
	if err == nil {
		rateErr = st.CheckLengthDropRate(*maxDropRate)
	}
	keep := err == nil && rateErr == nil
	if tableClose != nil {
		if cerr := tableClose(keep); err == nil {
			err = cerr
		}
	}
	if cerr := closeOut(keep); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("rl export: %w", err)
	}
	printExportStats(stderr, st, *out)
	if *statsPath != "" {
		if err := writeJSONFile(*statsPath, st); err != nil {
			return fmt.Errorf("rl export: writing statistics: %w", err)
		}
	}
	if rateErr != nil {
		what := "the records already written to stdout are incomplete"
		if *out != "" && *out != "-" {
			what = *out + " was not written"
		}
		return fmt.Errorf("rl export: %w (--max-drop-rate %g; %s): raise --max-sample-tokens or --max-prompt-tokens to the trainer's limit, or allow more with --max-drop-rate", rateErr, *maxDropRate, what)
	}
	return nil
}

// validFormat reports whether an export format appears in the supported format list.
func validFormat(f export.Format) bool {
	for _, x := range export.Formats() {
		if x == f {
			return true
		}
	}
	return false
}

// formatNames joins supported export format names for command help and errors.
func formatNames() string {
	var n []string
	for _, f := range export.Formats() {
		n = append(n, string(f))
	}
	return strings.Join(n, ", ")
}

// openOutput opens path for writing (mode 0600: training data is derived from
// private code) or returns def. The returned close function removes a partial
// file when the export failed.
func openOutput(path string, def io.Writer) (io.Writer, func(ok bool) error, error) {
	if path == "" || path == "-" {
		if def == nil {
			return nil, nil, errors.New("an output file is required here")
		}
		return def, func(bool) error { return nil }, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, nil, err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		return nil, nil, err
	}
	// The mode of OpenFile is for a new file: a regular file that was there keeps its own until it is set here, before it is
	// emptied and anything is written, so one whose mode cannot be set keeps its contents. A device (/dev/null) is written as is.
	fi, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, nil, err
	}
	regular := fi.Mode().IsRegular()
	if regular {
		if err := f.Chmod(0o600); err != nil {
			f.Close()
			return nil, nil, err
		}
		if err := f.Truncate(0); err != nil {
			f.Close()
			return nil, nil, err
		}
	}
	return f, func(ok bool) error {
		err := f.Close()
		if !ok && regular { // a device is never removed
			os.Remove(path)
		}
		return err
	}, nil
}

func printExportStats(w io.Writer, st export.Stats, out string) {
	dest := out
	if dest == "" || dest == "-" {
		dest = "stdout"
	}
	fmt.Fprintf(w, "exported %d %s records from %d of %d episodes to %s\n", st.Records, st.Format, st.Kept, st.Episodes, dest)
	if st.PromptTokens+st.ResponseTokens > 0 {
		fmt.Fprintf(w, "  tokens: %d prompt, %d response, %d trained\n", st.PromptTokens, st.ResponseTokens, st.TrainedTokens)
	}
	if len(st.ByRole) > 0 {
		fmt.Fprintf(w, "  by role: %s\n", kvLine(st.ByRole))
	}
	if len(st.BySplit) > 0 {
		fmt.Fprintf(w, "  by split: %s\n", kvLine(st.BySplit))
	}
	if len(st.Drops) > 0 {
		fmt.Fprintf(w, "  dropped: %s\n", kvLine(st.Drops))
	}
	if line := lengthDropLine(st); line != "" {
		fmt.Fprintf(w, "  dropped for length, by role: %s\n", line)
	}
	if st.Packed > 0 || len(st.PackFailed) > 0 {
		fmt.Fprintf(w, "  packed segments: %d (%d steps); not packed: %s\n", st.Packed, st.PackedSteps, kvLine(st.PackFailed))
	}
	if len(st.Redactions) > 0 {
		fmt.Fprintf(w, "  redacted: %s\n", kvLine(st.Redactions))
	}
	if len(st.TeacherSkipped) > 0 {
		fmt.Fprintf(w, "  teacher steps skipped (not in --teacher): %s\n", kvLine(st.TeacherSkipped))
	}
	for _, x := range st.Warnings {
		fmt.Fprintf(w, "  warning: %s\n", oneLineSafe(x))
	}
}

// lengthDropLine shows, for every role, how many of its candidate steps the length
// limits dropped ("worker=3/120 (2.5%)"), or "" when they dropped none.
func lengthDropLine(st export.Stats) string {
	rates := st.LengthDropRates()
	dropped := false
	for _, r := range rates {
		dropped = dropped || r > 0
	}
	if !dropped {
		return ""
	}
	roles := make([]string, 0, len(rates))
	for r := range rates {
		roles = append(roles, r)
	}
	sort.Strings(roles)
	parts := make([]string, len(roles))
	for i, r := range roles {
		d := st.DroppedByRole[r]
		parts[i] = fmt.Sprintf("%s=%d/%d (%.1f%%)", oneLineSafe(r), d["prompt_too_long"]+d["sample_too_long"], st.CandidatesByRole[r], 100*rates[r])
	}
	return strings.Join(parts, " ")
}

// kvLine formats integer counters in sorted key order and labels empty maps as none.
func kvLine(m map[string]int) string {
	if len(m) == 0 {
		return "none"
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%s=%d", oneLineSafe(k), m[k]) // keys come from recordings and task files
	}
	return strings.Join(parts, " ")
}

// ---- rl expand ----

func rlExpand(_ context.Context, args []string, stdout, stderr io.Writer) error {
	fs := newFlags("rl expand", stderr, "rl expand [flags] EXPORT.jsonl")
	table := fs.String("table", "", "the segment table written by rl export --table (default: the head of EXPORT.jsonl)")
	out := fs.String("o", "", "output file (default: stdout)")
	paths, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(paths) != 1 {
		return usageError(fs, "rl expand: pass exactly one canonical export")
	}
	in, err := os.Open(paths[0])
	if err != nil {
		return fmt.Errorf("rl expand: %w", err)
	}
	defer in.Close()
	var tr io.Reader
	if *table != "" {
		tf, err := os.Open(*table)
		if err != nil {
			return fmt.Errorf("rl expand: %w", err)
		}
		defer tf.Close()
		tr = tf
	}
	w, closeOut, err := openOutput(*out, stdout)
	if err != nil {
		return fmt.Errorf("rl expand: %w", err)
	}
	n, err := export.Expand(w, in, tr)
	if cerr := closeOut(err == nil); err == nil {
		err = cerr
	}
	if err != nil {
		return fmt.Errorf("rl expand: %w", err)
	}
	fmt.Fprintf(stderr, "expanded %d episodes\n", n)
	return nil
}

// ---- rl verify ----

// rlVerify replays every recorded prompt from the log and compares it with the
// hash of what was sent on the wire. A mismatch means the log cannot reproduce
// what the policy saw, so its data must not be trained on.
func rlVerify(_ context.Context, args []string, stdout, stderr io.Writer) error {
	fs := newFlags("rl verify", stderr, "rl verify RUN_DIR...")
	paths, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(paths) == 0 {
		return usageError(fs, "rl verify: pass one or more run directories")
	}
	samples, err := findSamples(paths)
	if err != nil {
		return fmt.Errorf("rl verify: %w", err)
	}
	var bad, unreadable int
	for _, s := range samples {
		run, err := traj.Open(s.Dir)
		if err != nil {
			unreadable++
			fmt.Fprintf(stdout, "%s: cannot open the log: %s\n", oneLineSafe(s.Dir), oneLineSafe(err.Error()))
			continue
		}
		for _, m := range run.Verify() {
			bad++
			fmt.Fprintf(stdout, "%s: %s: %s: %s\n", oneLineSafe(s.Dir), oneLineSafe(m.Req), oneLineSafe(m.Kind), oneLineSafe(m.Detail))
		}
	}
	fmt.Fprintf(stdout, "verified %d rollouts: %d mismatches, %d unreadable\n", len(samples), bad, unreadable)
	if bad > 0 || unreadable > 0 {
		return errors.New("rl verify: some rollouts do not replay; do not train on them")
	}
	return nil
}

// ---- rl reward ----

// rlReward re-scores rollouts under different weights, caps or target prices
// without running anything again. Scoring is a pure function of the recorded
// episode, so this is how reward shaping is iterated on.
func rlReward(_ context.Context, args []string, stdout, stderr io.Writer) error {
	fs := newFlags("rl reward", stderr, "rl reward [flags] RUN_DIR...")
	rewards := fs.String("rewards", "", "rewards.json with weights, caps, detectors (default: the documented defaults)")
	target := fs.String("target-price", "", "price and cache model episodes are repriced under: a preset or a model id (see -list-targets)")
	tasksFile := fs.String("tasks", "", "tasks file to score against (default: each rollout's task.json, whose hidden files are redacted)")
	blobsDir := fs.String("blobs", "", "with --tasks: blob store holding the tasks' hidden verifier files, which the hardcoded-value detector compares diffs against (default: blobs/ next to the tasks file, when it exists)")
	dry := fs.Bool("dry-run", false, "print the new rewards without rewriting episode.json")
	list := fs.Bool("list-targets", false, "list the target-price presets and exit")
	probes := fs.Bool("probes", true, "run compaction fidelity probes")
	redetect := fs.Bool("redetect-hacks", false, "forget the hack:* flags a previous scoring stored and detect them again (scoring never removes a flag by itself; use this after a detector was fixed)")
	paths, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if *list {
		for _, t := range reward.Targets() {
			fmt.Fprintln(stdout, t)
		}
		return nil
	}
	if len(paths) == 0 {
		return usageError(fs, "rl reward: pass one or more run directories")
	}
	cfg := reward.DefaultConfig()
	if *rewards != "" {
		if cfg, err = reward.LoadConfig(*rewards); err != nil {
			return fmt.Errorf("rl reward: %w", err)
		}
	}
	if *target != "" {
		if _, ok := reward.LookupTarget(*target); !ok {
			return fmt.Errorf("rl reward: unknown target price %q (see --list-targets)", *target)
		}
		cfg.TargetName = *target
		cfg.Target = cost.Model{}
	}
	cfg.Probes = cfg.Probes && *probes
	var byID map[string]rl.Task
	var hidden core.BlobGetter
	if *tasksFile != "" {
		ts, err := env.LoadTasks(*tasksFile)
		if err != nil {
			return fmt.Errorf("rl reward: %w", err)
		}
		byID = map[string]rl.Task{}
		for _, t := range ts {
			byID[t.ID] = t
		}
		dir := *blobsDir
		if d := filepath.Join(filepath.Dir(*tasksFile), "blobs"); dir == "" && dirExists(d) {
			dir = d
		}
		if dir != "" {
			store, err := events.NewDirBlobs(dir)
			if err != nil {
				return fmt.Errorf("rl reward: %w", err)
			}
			hidden = store.Get
		}
	} else if *blobsDir != "" {
		return usageError(fs, "rl reward: --blobs needs --tasks (a rollout's task.json has its hidden files redacted)")
	}
	samples, err := findSamples(paths)
	if err != nil {
		return fmt.Errorf("rl reward: %w", err)
	}
	// group_ite compares an episode with the rest of its rollout group, so the groups are priced first.
	var groupITE map[string][2]float64
	if cfg.Weights[reward.CompGroupITE] > 0 {
		eps := make([]*rl.Episode, len(samples))
		for i, s := range samples {
			eps[i] = s.Episode
		}
		if groupITE, err = reward.GroupITE(eps, cfg); err != nil {
			return fmt.Errorf("rl reward: %w", err)
		}
	}
	cache := newRunCache(4)
	// The tasks' repositories, searched for the literals the hardcoded-value detector finds (relative paths resolve
	// against the current directory, as for rollouts); one that cannot be searched is said once.
	git, gerr := env.NewGit(env.GitOptions{})
	if gerr != nil {
		fmt.Fprintf(stderr, "rl reward: git is unavailable (%v): the hardcoded-value detector rules out only literals of the prompt and the diff's context\n", gerr)
	} else {
		defer git.Close()
	}
	unsearchable := map[string]bool{}
	var before, after float64
	var n, hacks int
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "EPISODE\tBEFORE\tAFTER\tFLAGS")
	for _, s := range samples {
		ep := s.Episode
		if ep.Has(rl.FlagInfraError) {
			continue
		}
		task := taskFor(s, byID)
		blobs, err := blobsOf(s.Dir)
		if err != nil {
			return fmt.Errorf("rl reward: %s: %w", s.Dir, err)
		}
		c := cfg
		if g, ok := groupITE[rl.GroupKey(ep)]; ok {
			c.GroupITE = &g
		}
		c.Prompts = promptText(cache, s.Dir)
		// Where the run worked, from its own log: the detector cannot guess it (see traj.Run.WorkspaceRoots).
		run, err := cache.get(s.Dir)
		if err != nil {
			return fmt.Errorf("rl reward: %s: %w", s.Dir, err)
		}
		c.WorkspaceRoots = append(slices.Clone(cfg.WorkspaceRoots), run.WorkspaceRoots()...)
		was := ep.Reward.Total
		if *redetect {
			ep.Flags = slices.DeleteFunc(slices.Clone(ep.Flags), func(f string) bool { return strings.HasPrefix(f, "hack:") })
		}
		src := reward.DiffsFromBlobs(blobs.Get, hidden)
		if git == nil {
			// no search: reported once above
		} else if _, err := env.RepoContains(context.Background(), git, *task, "", "x"); err == nil {
			t := *task
			src = reward.WithRepo(src, func(lit string) (bool, error) {
				return env.RepoContains(context.Background(), git, t, "", lit)
			})
		} else if key := task.Repo.Path + "@" + task.Repo.Commit; !unsearchable[key] {
			unsearchable[key] = true
			fmt.Fprintf(stderr, "rl reward: the repository of %s cannot be searched (%v): the hardcoded-value detector rules out only literals of the prompt and the diff's context\n", task.ID, err)
		}
		if err := reward.Score(ep, task, c, src); err != nil {
			return fmt.Errorf("rl reward: %s: %w", ep.ID, err)
		}
		before, after, n = before+was, after+ep.Reward.Total, n+1
		if hasHack(ep) {
			hacks++
		}
		fmt.Fprintf(tw, "%s\t%.3f\t%.3f\t%s\n", oneLineSafe(ep.ID), was, ep.Reward.Total, oneLineSafe(strings.Join(ep.Flags, ",")))
		if !*dry {
			if err := writeJSONFile(filepath.Join(s.Dir, "episode.json"), ep); err != nil {
				return fmt.Errorf("rl reward: %s: %w", ep.ID, err)
			}
		}
	}
	tw.Flush()
	if n > 0 {
		fmt.Fprintf(stdout, "%d episodes rescored: mean reward %.3f -> %.3f, %d with hack flags%s\n", n, before/float64(n), after/float64(n), hacks, map[bool]string{true: " (dry run: nothing written)", false: ""}[*dry])
	}
	return nil
}

// hasHack reports whether an episode carries any flag with the hack: prefix.
func hasHack(ep *rl.Episode) bool {
	for _, f := range ep.Flags {
		if strings.HasPrefix(f, "hack:") {
			return true
		}
	}
	return false
}

// taskFor picks the task a rollout is scored against: the caller's tasks file
// (which still has the hidden files the hardcoding detector compares against),
// else the task.json the runner stored.
func taskFor(s sample, byID map[string]rl.Task) *rl.Task {
	if t, ok := byID[s.Episode.TaskID]; ok {
		return &t
	}
	if t, err := readTask(s.Dir); err == nil {
		return t
	}
	return &rl.Task{ID: s.Episode.TaskID}
}

// ---- rl show ----

func rlShow(_ context.Context, args []string, stdout, stderr io.Writer) error {
	fs := newFlags("rl show", stderr, "rl show [flags] RUN_DIR [TASK/SAMPLE]")
	asJSON := fs.Bool("json", false, "print the summary (or the episode) as JSON")
	paths, err := parseInterspersed(fs, args)
	if err != nil {
		return err
	}
	if len(paths) == 0 || len(paths) > 2 {
		return usageError(fs, "rl show: pass a run directory, and optionally task/sample")
	}
	if len(paths) == 2 {
		return showEpisode(filepath.Join(paths[0], filepath.FromSlash(paths[1])), *asJSON, stdout)
	}
	b, err := os.ReadFile(filepath.Join(paths[0], "summary.json"))
	if err != nil {
		if os.IsNotExist(err) {
			return showEpisode(paths[0], *asJSON, stdout) // a sample directory
		}
		return fmt.Errorf("rl show: %w", err)
	}
	if *asJSON {
		_, err := stdout.Write(b)
		return err
	}
	var sum env.Summary
	if err := json.Unmarshal(b, &sum); err != nil {
		return fmt.Errorf("rl show: summary.json: %w", err)
	}
	printSummary(stdout, &sum)
	return nil
}

func printSummary(w io.Writer, s *env.Summary) {
	w = termText{w} // a summary may be one somebody else's run wrote
	state := "finished"
	switch {
	case s.Partial:
		state = "running (partial)"
	case s.Interrupted:
		state = "interrupted"
	}
	fmt.Fprintf(w, "run %s: %s; %d tasks x %d samples\n", oneLineSafe(s.RunID), state, s.Tasks, s.Group)
	fmt.Fprintf(w, "  rollouts %d: %d completed (%d resumed), %d infra errors, %d cancelled, %d pending", s.Rollouts, s.Completed, s.Resumed, s.Infra, s.Cancelled, s.Pending)
	if s.Capped > 0 {
		fmt.Fprintf(w, ", %d not run (spend cap)", s.Capped)
	}
	if s.Skipped > 0 {
		fmt.Fprintf(w, ", %d skipped (missing tools)", s.Skipped)
	}
	fmt.Fprintln(w)
	fmt.Fprintf(w, "  spent $%.4f in all (every attempt, failed ones included; ledger.jsonl)\n", s.SpentUSD)
	fmt.Fprintf(w, "  pass rate %.1f%%   mean score %.3f   mean reward %.3f   hack rate %.1f%%   budget rate %.1f%%\n", 100*s.PassRate, s.MeanScore, s.MeanReward, 100*s.HackRate, 100*s.BudgetRate)
	fmt.Fprintf(w, "  mean cost $%.4f   mean ITE %.0f   mean requests %.1f   mean steps %.1f   mean wall %.1fs\n", s.MeanCostUSD, s.MeanITE, s.MeanRequests, s.MeanSteps, s.MeanWallMs/1000)
	if len(s.PerTask) > 0 {
		fmt.Fprintln(w)
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		fmt.Fprintln(tw, "TASK\tSAMPLES\tPASSED\tPASS%\tREWARD\tCOST")
		for _, t := range s.PerTask {
			fmt.Fprintf(tw, "%s\t%d\t%d\t%.0f\t%.3f\t$%.4f\n", oneLineSafe(t.ID), t.Samples, t.Passed, 100*t.PassRate, t.MeanReward, t.MeanCostUSD)
		}
		tw.Flush()
	}
	for _, e := range s.Skips {
		fmt.Fprintf(w, "skipped: %s (%d rollouts): %s\n", oneLineSafe(e.Task), e.Rollouts, oneLineSafe(e.Reason))
	}
	for _, e := range s.InfraErrors {
		fmt.Fprintf(w, "infra: %s/%d after %d attempts: %s\n", oneLineSafe(e.Task), e.Sample, e.Attempts, oneLineSafe(e.Message))
	}
	for _, x := range s.Warnings {
		fmt.Fprintf(w, "warning: %s\n", oneLineSafe(x))
	}
}

func showEpisode(dir string, asJSON bool, w io.Writer) error {
	ep, err := readEpisode(dir)
	if err != nil {
		return fmt.Errorf("rl show: %w", err)
	}
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", " ")
		return enc.Encode(ep)
	}
	w = termText{w} // an episode is a recording, maybe somebody else's
	fmt.Fprintf(w, "episode %s (group %s)\n", ep.ID, ep.Group)
	fmt.Fprintf(w, "  policy %s   harness %s   renderer %s\n", ep.Policy.Model, ep.Harness.Version, ep.Harness.Renderer)
	if v := ep.Outcome.Verifier; v != nil {
		fmt.Fprintf(w, "  verifier: pass=%v score=%.2f (%d ms)   claimed: %s\n", v.Pass, v.Score, v.Ms, ep.Outcome.Claimed)
	} else {
		fmt.Fprintf(w, "  no verifier verdict   claimed: %s\n", ep.Outcome.Claimed)
	}
	fmt.Fprintf(w, "  reward %.3f %s\n", ep.Reward.Total, componentLine(ep.Reward.Components))
	fmt.Fprintf(w, "  cost $%.4f (repriced %.0f ITE under %q), %d requests, %.1fs\n", ep.Cost.USD, ep.Cost.ITE, ep.Cost.Target, ep.Cost.Requests, float64(ep.Cost.WallMs)/1000)
	if len(ep.Flags) > 0 {
		fmt.Fprintf(w, "  flags: %s\n", strings.Join(ep.Flags, " "))
	}
	fmt.Fprintln(w)
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	fmt.Fprintln(tw, "AGENT\tROLE\tSTATUS\tSTEPS\tSEGMENTS\tTRAINABLE\tREWARD\tIN\tCACHED\tOUT")
	for _, a := range ep.Agents {
		var in, cached, out, train int
		for _, s := range a.Steps {
			in += s.Usage.InputTokens
			cached += s.Usage.CacheReadTokens
			out += s.Usage.OutputTokens
			if s.Trainable {
				train++
			}
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%d\t%d\t%d\t%.3f\t%d\t%d\t%d\n", a.ID, a.Role, a.Status, len(a.Steps), len(a.Segments), train, a.Reward.Total, in, cached, out)
	}
	tw.Flush()
	if len(ep.Signals) > 0 {
		fmt.Fprintf(w, "\nsignals: %s\n", floatLine(ep.Signals))
	}
	for _, n := range ep.Reward.Notes {
		fmt.Fprintf(w, "note: %s\n", oneLineSafe(n)) // a note can quote a file name, newlines and all
	}
	return nil
}

// componentLine wraps formatted score components in parentheses, omitting the wrapper for an empty
// map.
func componentLine(m map[string]float64) string {
	if len(m) == 0 {
		return ""
	}
	return "(" + floatLine(m) + ")"
}

// floatLine formats score components in sorted key order with three significant digits.
func floatLine(m map[string]float64) string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, len(keys))
	for i, k := range keys {
		parts[i] = fmt.Sprintf("%s=%.3g", k, m[k])
	}
	return strings.Join(parts, " ")
}

// termText writes what it is given without terminal controls (tools.SanitizeForTerminal): for the human-readable view of a
// file that is not ours to trust. It reports the length it was given as written.
type termText struct{ w io.Writer }

// Write implements io.Writer.
func (t termText) Write(p []byte) (int, error) {
	if _, err := io.WriteString(t.w, tools.SanitizeForTerminal(string(p))); err != nil {
		return 0, err
	}
	return len(p), nil
}

// defaultRedactSalt is the person's redaction salt, kept in <state>/redact-salt: 32 random bytes as hex, made the first time and
// read after (readable by the person only). Equal secrets get equal tokens in every export of theirs, and no one without the
// file can tell which secret a token stands for by hashing guesses.
func defaultRedactSalt(state string) (string, error) {
	path := filepath.Join(state, "redact-salt")
	if b, err := os.ReadFile(path); err == nil {
		if s := strings.TrimSpace(string(b)); len(s) >= 32 {
			return s, nil
		}
		return "", fmt.Errorf("%s is not a salt this program made", path)
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err := os.MkdirAll(state, 0o700); err != nil {
		return "", err
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if errors.Is(err, os.ErrExist) {
		return defaultRedactSalt(state) // another export made it a moment ago
	}
	if err != nil {
		return "", err
	}
	s := hex.EncodeToString(buf)
	_, werr := f.WriteString(s + "\n")
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr != nil {
		os.Remove(path)
		return "", werr
	}
	return s, nil
}

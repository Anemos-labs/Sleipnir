package config

import (
	"fmt"
	"math"
	"net"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/anemos-labs/sleipnir/internal/perm"
)

var (
	envNameRE    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	headerNameRE = regexp.MustCompile("^[!#$%&'*+.^_`|~0-9A-Za-z-]+$")
)

var (
	dialects  = []string{DialectAnthropic, DialectOpenAIChat, DialectOpenAIResponses}
	permModes = []perm.Mode{perm.ModeDefault, perm.ModeAcceptEdits, perm.ModePlan, perm.ModeBypass, perm.ModeYolo}
	cacheTTLs = []string{"5m", "1h"}
)

type validator struct{ issues []Issue }

// add appends a formatted validation issue and retains an independent copy of its configuration
// path segments.
func (v *validator) add(sev Severity, segs []string, format string, args ...any) {
	v.issues = append(v.issues, Issue{
		Severity: sev,
		Path:     fmtPath(segs),
		Message:  fmt.Sprintf(format, args...),
		segs:     cloneSegs(segs),
	})
}

// err appends an error-severity validation issue at the supplied field path.
func (v *validator) err(segs []string, format string, args ...any) {
	v.add(SeverityError, segs, format, args...)
}

// warn appends a warning-severity validation issue at the supplied field path.
func (v *validator) warn(segs []string, format string, args ...any) {
	v.add(SeverityWarning, segs, format, args...)
}

// seg constructs a field-path slice for validation diagnostics.
func seg(parts ...string) []string { return parts }

// Validate checks the values of a configuration and returns what it finds:
// errors for values that cannot work (an unknown dialect, a negative limit, a
// malformed URL), warnings for things that work but are probably not intended
// (unknown keys, bypass mode, a model on a provider that is not configured).
// It never modifies c. Issues carry the field path; Load adds file and line.
func (c *Config) Validate() []Issue {
	v := &validator{}
	for _, name := range sortedKeys(c.Providers) {
		v.provider(name, c.Providers[name])
	}
	v.models(c)
	v.permissions(c.Permissions)
	v.cache(c.Cache)
	v.resources(c.Resources)
	v.storage(c.Storage)
	if m := strings.ToLower(strings.TrimSpace(c.Memory.Semantic)); m != "" && !slices.Contains(SemanticModes, m) {
		v.err(seg("memory", "semantic"), "must be \"roles\", \"provider\" or \"off\", got %q", c.Memory.Semantic)
	}
	v.agents(c.Agents)
	v.tools(c.Tools)
	for _, k := range sortedKeys(c.Extra) {
		if strings.HasPrefix(k, "$") { // "$schema" and friends
			continue
		}
		v.warn(seg(k), "unknown key %q; it is kept but has no effect", k)
		v.issues[len(v.issues)-1].code = codeUnknownKey
	}
	return v.issues
}

func (v *validator) provider(name string, p Provider) {
	base := seg("providers", name)
	switch {
	case name == "" || strings.TrimSpace(name) != name || strings.ContainsAny(name, " \t\r\n"):
		v.err(base, "provider names cannot be empty or contain whitespace")
	case strings.Contains(name, "/"):
		v.err(base, "provider names cannot contain '/': model references are written provider/model")
	}
	if p.Dialect != "" && !slices.Contains(dialects, p.Dialect) {
		v.err(append(slices.Clone(base), "dialect"), "unknown dialect %q (valid: %s)", p.Dialect, strings.Join(dialects, ", "))
	}
	switch {
	case p.Auth != "" && p.Auth != AuthChatGPTPlan:
		v.err(append(slices.Clone(base), "auth"), "unknown auth %q (valid: %s, or leave it out for an API key)", p.Auth, AuthChatGPTPlan)
	case p.Auth == AuthChatGPTPlan && p.Dialect != "" && p.Dialect != DialectOpenAIResponses:
		v.err(append(slices.Clone(base), "auth"), "a ChatGPT plan is used through the %s dialect", DialectOpenAIResponses)
	}
	if p.BaseURL != "" {
		v.baseURL(append(slices.Clone(base), "base_url"), p.BaseURL)
	}
	if p.APIKeyEnv != "" && !envNameRE.MatchString(p.APIKeyEnv) {
		// The value is deliberately not echoed: a real key pasted here must not
		// end up in a log.
		v.err(append(slices.Clone(base), "api_key_env"), "must be the NAME of an environment variable (letters, digits and underscores), not the key itself")
	}
	for _, h := range sortedKeys(p.Headers) {
		hs := append(slices.Clone(base), "headers", h)
		if !headerNameRE.MatchString(h) {
			v.err(hs, "not a valid HTTP header name")
		}
		if strings.ContainsAny(p.Headers[h], "\r\n\x00") {
			v.err(hs, "header values cannot contain line breaks or NUL")
		}
	}
	for i, h := range p.AllowHosts {
		if msg := allowHostProblem(h); msg != "" {
			v.err(append(slices.Clone(base), "allow_hosts", fmt.Sprintf("[%d]", i)), "%s", msg)
		}
	}
	if p.AllowInsecureHTTP {
		v.warn(append(slices.Clone(base), "allow_insecure_http"), "the API key will be sent over plain http to non-local hosts; use https unless the network is one you fully trust")
	}
	v.providerOptions(base, p)
}

// baseURL validates absolute HTTP(S) endpoints and warns about embedded credentials or
// non-loopback plain HTTP.
func (v *validator) baseURL(segs []string, raw string) {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
		v.err(segs, "must be an absolute http(s) URL such as https://api.example.com/v1")
		return
	}
	if u.User != nil {
		v.warn(segs, "the URL embeds credentials; keep them out of configuration files")
	}
	if u.Scheme == "http" && !isLoopback(u.Hostname()) {
		v.warn(segs, "plain http sends prompts and the API key unencrypted; use https unless this is a local endpoint")
	}
}

// allowHostProblem says what is wrong with an allow_hosts entry ("" if nothing): it
// must be a host name or IP literal with an optional port, and nothing else.
func allowHostProblem(s string) string {
	if s == "" || strings.TrimSpace(s) != s {
		return "must not be empty or padded with spaces"
	}
	if strings.ContainsAny(s, "/\\@?# \t\r\n") || strings.Contains(s, "://") {
		return "must be a host such as gateway.example.com or gateway.example.com:8443, not a URL"
	}
	u, err := url.Parse("//" + s)
	if err != nil || u.Hostname() == "" || u.Host != s {
		return "is not a valid host name or address"
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err != nil || n < 1 || n > 65535 {
			return "has an invalid port"
		}
	} else if strings.HasSuffix(u.Host, ":") {
		return "has an empty port"
	}
	return ""
}

// isLoopback accepts localhost names and literal loopback IP addresses without DNS resolution.
func isLoopback(host string) bool {
	if host == "localhost" || strings.HasSuffix(host, ".localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func (v *validator) models(c *Config) {
	// The provider named by a reference is deliberately not looked up: built-in
	// providers need no entry in the file, so absence proves nothing.
	check := func(segs []string, ref string) {
		if ref == "" {
			return
		}
		if _, _, ok := SplitModelRef(ref); !ok {
			v.err(segs, "must look like \"provider/model\", got %q", ref)
		}
	}
	check(seg("models", "default"), c.Models.Default)
	for _, role := range sortedKeys(c.Models.Roles) {
		rs := seg("models", "roles", role)
		if role == "" || strings.ContainsAny(role, " \t\r\n") {
			v.err(rs, "role names cannot be empty or contain whitespace")
		}
		if c.Models.Roles[role] == "" {
			v.err(rs, "must look like \"provider/model\"")
			continue
		}
		check(rs, c.Models.Roles[role])
	}
}

// mode accepts unset permission modes, rejects unknown modes, and warns about bypass and yolo
// behavior.
func (v *validator) mode(segs []string, mode string) {
	if mode == "" {
		return
	}
	if !slices.Contains(permModes, perm.Mode(mode)) {
		names := make([]string, len(permModes))
		for i, m := range permModes {
			names[i] = string(m)
		}
		v.err(segs, "unknown permission mode %q (valid: %s)", mode, strings.Join(names, ", "))
		return
	}
	switch perm.Mode(mode) {
	case perm.ModeBypass:
		v.warn(segs, "bypass mode turns off permission prompts except for very dangerous commands; use it only where a mistake is cheap")
	case perm.ModeYolo:
		v.warn(segs, "yolo mode never asks anything, dangerous commands included; use it only inside a sandbox")
	}
}

// rules checks a list of permission rules with the permission engine's own
// parser, so a rule this accepts is a rule the engine will accept.
func (v *validator) rules(segs []string, action perm.Action, rules []string) {
	seen := map[string]bool{}
	for i, r := range rules {
		rs := append(slices.Clone(segs), fmt.Sprintf("[%d]", i))
		if strings.TrimSpace(r) == "" {
			v.err(rs, "rules cannot be empty")
			continue
		}
		if _, err := perm.ParseRule(action, r); err != nil {
			v.err(rs, "%s", strings.TrimPrefix(err.Error(), "perm: "))
			continue
		}
		if seen[r] {
			v.warn(rs, "duplicate rule %q", r)
		}
		seen[r] = true
	}
}

// permissions validates global and per-role modes and rules, checking role names and allow/deny
// overlap in sorted role order.
func (v *validator) permissions(p Permissions) {
	v.mode(seg("permissions", "mode"), p.Mode)
	if _, err := perm.NormalGitMode(p.Git); err != nil {
		v.err(seg("permissions", "git"), "%v", err)
	}
	v.rules(seg("permissions", "allow"), perm.Allow, p.Allow)
	v.rules(seg("permissions", "ask"), perm.Ask, p.Ask)
	v.rules(seg("permissions", "deny"), perm.Deny, p.Deny)
	v.overlap(seg("permissions"), p.Allow, p.Deny)
	switch p.Review.Level {
	case "", "off", "risky", "all":
	default:
		v.err(seg("permissions", "review", "level"), "must be off, risky or all, got %q", p.Review.Level)
	}
	if m := p.Review.Model; m != "" && !ValidModelRef(m) {
		v.err(seg("permissions", "review", "model"), "must look like \"provider/model\", without spaces or invisible characters, got %q", m)
	}
	if t := p.Review.Threshold; t < 0 || t > 1 {
		v.err(seg("permissions", "review", "threshold"), "must be above 0 and at most 1 (0: 0.5), got %v", t)
	}
	for _, role := range sortedKeys(p.Roles) {
		r := p.Roles[role]
		base := seg("permissions", "roles", role)
		if role == "" || strings.ContainsAny(role, " \t\r\n") {
			v.err(base, "role names cannot be empty or contain whitespace")
		}
		v.mode(append(slices.Clone(base), "mode"), r.Mode)
		v.rules(append(slices.Clone(base), "allow"), perm.Allow, r.Allow)
		v.rules(append(slices.Clone(base), "ask"), perm.Ask, r.Ask)
		v.rules(append(slices.Clone(base), "deny"), perm.Deny, r.Deny)
		v.overlap(base, r.Allow, r.Deny)
	}
}

// overlap warns about a rule that is both allowed and denied: whichever the
// engine prefers, the file is contradicting itself.
func (v *validator) overlap(base []string, allow, deny []string) {
	for i, r := range allow {
		if slices.Contains(deny, r) {
			v.warn(append(slices.Clone(base), "allow", fmt.Sprintf("[%d]", i)), "rule %q is in both allow and deny", r)
		}
	}
}

// nonNegative records a validation error at the supplied path when n is negative.
func (v *validator) nonNegative(segs []string, n int) {
	if n < 0 {
		v.err(segs, "must not be negative, got %d", n)
	}
}

// cache validates nonnegative cache budgets and limits and restricts explicit shared TTL values to
// 5m or 1h.
func (v *validator) cache(c Cache) {
	v.nonNegative(seg("cache", "instruction_max_tokens"), c.InstructionMaxTokens)
	if c.SharedTTL != "" && !slices.Contains(cacheTTLs, c.SharedTTL) {
		v.err(seg("cache", "shared_ttl"), "must be \"5m\" or \"1h\", got %q", c.SharedTTL)
	}
	v.nonNegative(seg("cache", "min_layer_for_breakpoint"), c.MinLayerForBreakpoint)
	if n := c.CompactAtPercent; n != 0 && (n < 10 || n > 90) {
		v.err(seg("cache", "compact_at_percent"), "must be between 10 and 90 (percent of the model's context window), got %d", n)
	}
	v.nonNegative(seg("cache", "compact_threshold_tokens"), c.CompactThresholdTokens)
	v.nonNegative(seg("cache", "thread_soft_limit_tokens"), c.ThreadSoftLimitTokens)
	if c.CompactionMode != "" && c.CompactionMode != "background" && c.CompactionMode != "blocking" {
		v.err(seg("cache", "compaction_mode"), "must be \"background\" or \"blocking\", got %q", c.CompactionMode)
	}
	if n := c.AttachedImages; n < -1 || n > 20 {
		v.err(seg("cache", "attached_images"), "must be between -1 (no image attached, each described) and 20, got %d", n)
	}
	v.nonNegative(seg("cache", "hot_max_tokens"), c.HotMaxTokens)
	v.nonNegative(seg("cache", "affinity_shards"), c.AffinityShards)
}

// storage validates the housekeeping settings: a known mode and an age written as `sleipnir storage clean` takes one.
func (v *validator) storage(s Storage) {
	if m := strings.ToLower(strings.TrimSpace(s.Clean)); m != "" && m != StorageCleanAuto && m != StorageCleanOff {
		v.err(seg("storage", "clean"), "must be \"auto\" or \"off\", got %q", s.Clean)
	}
	if a := strings.TrimSpace(s.WorktreeIdle); a != "" && !validAge(a) {
		v.err(seg("storage", "worktree_idle"), "must be an age of an hour or more, such as 3d, 36h or 2w, got %q", s.WorktreeIdle)
	}
}

// validAge reports whether s is an age of at least an hour: a number of days (3d) or weeks (2w), or a Go duration (36h). An
// automatic cleanup that reclaims the trees of a session minutes after it stopped is a typo, not a policy.
func validAge(s string) bool {
	d, ok := ParseAge(s)
	return ok && d >= time.Hour
}

// resources validates the machine share: counts are not negative and the priority is one of the two.
func (v *validator) resources(r Resources) {
	v.nonNegative(seg("resources", "cpus"), r.CPUs)
	v.nonNegative(seg("resources", "heavy_slots"), r.HeavySlots)
	v.nonNegative(seg("resources", "memory_reserve_mb"), r.MemoryReserveMB)
	if r.MemoryLimit != "" && r.MemoryLimit != "on" && r.MemoryLimit != "off" {
		v.err(seg("resources", "memory_limit"), "must be \"on\" or \"off\", got %q", r.MemoryLimit)
	}
	if r.Priority != "" && r.Priority != "low" && r.Priority != "normal" {
		v.err(seg("resources", "priority"), "must be \"low\" or \"normal\", got %q", r.Priority)
	}
}

// agentWork are the work kinds an agents.models entry may name.
var agentWork = map[string]bool{"plan": true, "code": true, "test": true, "review": true, "research": true, "docs": true, "any": true}

// agents checks the delegation policy.
func (v *validator) agents(a Agents) {
	v.nonNegative(seg("agents", "max_concurrent"), a.MaxConcurrent)
	v.nonNegative(seg("agents", "max_total"), a.MaxTotal)
	v.nonNegative(seg("agents", "max_depth"), a.MaxDepth)
	v.nonNegative(seg("agents", "max_children"), a.MaxChildren)
	switch a.Review {
	case "", "cross-family", "any", "off":
	default:
		v.err(seg("agents", "review"), "must be cross-family, any or off, got %q", a.Review)
	}
	switch a.Frontier.Access {
	case "", "question", "read":
	default:
		v.err(seg("agents", "frontier", "access"), "must be question or read, got %q", a.Frontier.Access)
	}
	v.nonNegative(seg("agents", "frontier", "max_calls"), a.Frontier.MaxCalls)
	for i, m := range a.Models {
		at := seg("agents", "models", strconv.Itoa(i))
		if strings.TrimSpace(m.Model) == "" {
			v.err(at, "needs a model")
		}
		for _, w := range m.Work {
			if !agentWork[w] {
				v.err(at, "unknown work %q: want plan, code, test, review, research, docs or any", w)
			}
		}
		v.nonNegative(append(at, "max_concurrent"), m.MaxConcurrent)
	}
}

// tools validates output and timeout bounds, checks timeout ordering, and diagnoses malformed web
// host entries.
func (v *validator) tools(t Tools) {
	v.nonNegative(seg("tools", "max_output_chars"), t.MaxOutputChars)
	v.nonNegative(seg("tools", "default_timeout_sec"), t.DefaultTimeoutSec)
	v.nonNegative(seg("tools", "max_timeout_sec"), t.MaxTimeoutSec)
	if t.MaxTimeoutSec > 0 && t.DefaultTimeoutSec > t.MaxTimeoutSec {
		v.err(seg("tools", "default_timeout_sec"), "the default timeout (%ds) exceeds the maximum (%ds)", t.DefaultTimeoutSec, t.MaxTimeoutSec)
	}
	for i, h := range t.WebAllowHosts {
		hs := seg("tools", "web_allow_hosts", fmt.Sprintf("[%d]", i))
		switch {
		case strings.TrimSpace(h) == "":
			v.err(hs, "hosts cannot be empty")
		case strings.Contains(h, "://") || strings.Contains(h, "/"):
			v.warn(hs, "give the host name only (for example example.com), not a URL")
		}
	}
}

// ParseAge reads a duration the way a person writes one for a directory of old things: 36h, 90m, 30d, 2w, or 0. NaN, an
// infinity, a negative number and a number of days past what a duration holds are refused (ok false).
func ParseAge(s string) (d time.Duration, ok bool) {
	s = strings.TrimSpace(s)
	for _, u := range []struct {
		suffix string
		unit   time.Duration
	}{{"d", 24 * time.Hour}, {"w", 7 * 24 * time.Hour}} {
		if n, cut := strings.CutSuffix(s, u.suffix); cut {
			v, err := strconv.ParseFloat(n, 64)
			if err != nil || math.IsNaN(v) || v < 0 || v*float64(u.unit) >= math.MaxInt64 {
				return 0, false
			}
			return time.Duration(v * float64(u.unit)), true
		}
	}
	d, err := time.ParseDuration(s)
	if err != nil || d < 0 {
		return 0, false
	}
	return d, true
}

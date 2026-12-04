/* fixtures/plugins.js: a plugin catalogue (window.SLPLUGINS) in the shape of GET /api/plugins (docs/WEB-API.md), and a small in-memory
 * SL.api that answers the plugin routes from it, for the node tests of the Plugins page (plugindata.mjs loads it). Every id of the
 * registry is listed; a few are off, one waits for another (pending), hooks failed to load (error), one waits for the session to start
 * again (restart), and one external plugin is installed. Nothing here ships. */
(function (G) {
  'use strict';
  const C = (kind, name) => ({ kind, name });
  const row = (id, title, category, description, o) => Object.assign({ id, title, description, category, core: false, experimental: false, external: false, default: true, enabled: true, state: 'on', reason: '', layer: 'profile', requires: [], contributes: [], config_schema: null, config: {} }, o || {});
  const core = (id, title, description, contributes) => row(id, title, 'core', description, { core: true, layer: 'default', reason: 'Sleipnir cannot run without it', contributes: contributes || [] });
  const plugins = [
    /* tools */
    row('fs', 'Files', 'tools', 'Read, write and edit files inside the project.', { contributes: [C('tool', 'read'), C('tool', 'write'), C('tool', 'edit'), C('tool', 'glob'), C('tool', 'grep')] }),
    row('shell', 'Shell', 'tools', 'Run commands in the project, behind the permission rules.', { contributes: [C('tool', 'bash')] }),
    row('web', 'Web', 'tools', 'Fetch web pages and search the web; page text is data, never instructions.', { enabled: false, state: 'off', layer: 'user', contributes: [C('tool', 'web_fetch'), C('tool', 'web_search')],
      config_schema: { type: 'object', properties: { allow_domains: { type: 'string', title: 'Allowed domains', description: 'comma-separated; empty allows every domain' }, timeout_s: { type: 'integer', title: 'Timeout (seconds)', minimum: 1, maximum: 120, default: 20 } } } }),
    row('recall', 'Recall', 'tools', 'Search what earlier sessions of this project said and did.', { contributes: [C('tool', 'recall')] }),
    row('skill', 'Skill loader', 'tools', 'Lets an agent load a skill when the task needs it.', { contributes: [C('tool', 'skill')], requires: ['skills'] }),
    row('memory', 'Memory', 'tools', 'Notes an agent keeps across compactions.', { contributes: [C('tool', 'memory')] }),
    row('plan', 'Plan', 'tools', 'Keeps each agent\'s plan in front of it.', { contributes: [C('tool', 'plan'), C('web.card', 'plan')] }),
    row('mcp', 'MCP client', 'tools', 'Connect the tool servers listed in the configuration.', { contributes: [C('tool', 'mcp__*'), C('slash', 'mcp'), C('web.setting', 'MCP servers')] }),
    /* extensions */
    row('skills', 'Skills', 'extensions', 'Skills from ~/.sleipnir/skills and the project.', { contributes: [C('skill', '*'), C('slash', 'skills')] }),
    row('builtin-skills', 'Built-in skills', 'extensions', 'The skills that ship with Sleipnir (Blender, reverse engineering ...).', { contributes: [C('skill', 'blender'), C('skill', 'reverse-engineering')] }),
    row('commands', 'Custom commands', 'extensions', 'Your own slash commands from .sleipnir/commands.', { contributes: [C('slash', '*')] }),
    row('hooks', 'Hooks', 'extensions', 'Commands that run before and after tool calls.', { state: 'error', reason: 'hooks.json line 4: unknown event "PreTool" (did you mean "PreToolUse"?)', contributes: [C('hook', 'PreToolUse'), C('hook', 'PostToolUse')] }),
    row('instructions', 'Instruction files', 'extensions', 'AGENTS.md and CLAUDE.md read into the shared prompt.', { contributes: [C('prompt', 'AGENTS.md')] }),
    /* agents */
    row('agents', 'Child agents', 'agents', 'Agents may start child agents for parts of a job.', { state: 'restart', reason: 'applies when the session starts again', layer: 'project', contributes: [C('tool', 'agent'), C('role', '*'), C('slash', 'agents')] }),
    row('goal', 'Standing goals', 'agents', '/goal: work until a goal is met, judged on evidence.', { contributes: [C('slash', 'goal'), C('event', 'goal')], config_schema: { type: 'object', properties: { max_turns: { type: 'integer', title: 'Turns at most', minimum: 1, default: 40 } } }, config: { max_turns: 60 } }),
    row('lessons', 'Lesson memory', 'agents', 'What earlier goals taught, recalled when a goal starts.', { requires: ['goal'], contributes: [C('prompt', 'lessons')] }),
    row('research', 'Deep research', 'agents', 'The agents research a question on the web, every quote checked on its page, and publish a wiki.', { state: 'pending', reason: 'needs web', requires: ['web', 'goal'], contributes: [C('tool', 'research'), C('slash', 'research')],
      config_schema: { type: 'object', properties: { model: { type: 'string', title: 'Model', description: 'the model the researchers run on; empty uses the session\'s' } } } }),
    row('scan', 'Deep scan', 'agents', 'The agents map a repository at a pinned commit and report only the holes the sandbox reproduced.', { experimental: true, default: false, enabled: false, state: 'off', requires: ['goal'], contributes: [C('tool', 'scan'), C('slash', 'scan'), C('cli', 'scan')], config_schema: { type: 'object', properties: { depth: { type: 'string', title: 'Depth', enum: ['quick', 'deep'], default: 'quick' }, sandbox: { type: 'boolean', title: 'Reproduce in a sandbox', default: true } } } }),
    row('delivery', 'GitHub delivery', 'agents', 'Auto-fix CI and reviews, and Auto-merge, for each objective.', { default: false, enabled: false, state: 'off', contributes: [C('slash', 'delivery')] }),
    row('recon', 'Project survey', 'agents', 'A short survey of the project in the shared prompt.', { contributes: [C('prompt', 'recon'), C('slash', 'recon')] }),
    /* interface */
    row('view:workspace', 'Workspace view', 'interface', 'Files, Changes and Checkpoints, with the diff.', { contributes: [C('web.view', 'Files'), C('web.view', 'Changes'), C('web.view', 'Checkpoints')] }),
    row('view:cache', 'Cache view', 'interface', 'The prompt by layer, requests and cache breaks.', { contributes: [C('web.view', 'Cache')] }),
    row('view:memory', 'Memory view', 'interface', 'The agents\' notes, the instruction files and the lessons.', { enabled: false, state: 'off', layer: 'user', contributes: [C('web.view', 'Memory')] }),
    row('view:sessions', 'Sessions view', 'interface', 'Live and recorded sessions: resume, replay, prune.', { contributes: [C('web.view', 'Sessions')] }),
    row('view:tools', 'Tools view', 'interface', 'Every sleipnir command with a form, Doctor and Schedule.', { contributes: [C('web.view', 'Tools'), C('web.view', 'Doctor'), C('web.view', 'Schedule')] }),
    row('view:plugins', 'Plugins view', 'interface', 'This page: turn parts of Sleipnir on and off.', { contributes: [C('web.view', 'Plugins')] }),
    /* external */
    row('acme-review', 'Acme review', 'external', 'Reviews each change against the Acme style guide.', { external: true, experimental: true, default: false, enabled: false, state: 'off', layer: 'default', contributes: [C('skill', 'acme-style'), C('slash', 'acme-review'), C('web.card', 'Acme review')], config_schema: { type: 'object', properties: { strict: { type: 'boolean', title: 'Strict', description: 'fail a change on any finding', default: false } } } }),
    /* core */
    core('core:kernel', 'Kernel', 'The plugin registry and the event bus everything else plugs into.'),
    core('core:config', 'Configuration', 'Reads the layered configuration files.', [C('cli', 'config')]),
    core('core:session-log', 'Session log', 'Records every session so it can be resumed and replayed.', [C('cli', 'sessions')]),
    core('core:agent-loop', 'Agent loop', 'Sends the prompt, runs the tools, appends the results.'),
    core('core:providers', 'Providers', 'Reaches the model endpoints and keeps their keys.', [C('cli', 'login'), C('provider', '*')]),
    core('core:web-shell', 'Web shell', 'This page\'s frame: the header, the rails and the chat.'),
    core('checkpoints', 'Checkpoints', 'A snapshot of the files before each change, for /rewind.', [C('slash', 'rewind')]),
    core('view:settings', 'Settings view', 'Models, roles, budget, permissions and the rest.', [C('web.view', 'Settings')]),
  ];
  const catalogue = {
    profile: 'standard',
    profiles: [
      { id: 'standard', title: 'Standard', description: 'Everything Sleipnir does by default.' },
      { id: 'minimal', title: 'Minimal', description: 'One agent with the file and shell tools: nothing else in the prompt.' },
      { id: 'headless', title: 'Headless', description: 'Standard without the web views, for scripts and CI.' },
    ],
    restart: true,
    plugins,
    /* the programs and tool servers the plugins that are on use (GET /api/needs): Blender located, uv on PATH, the Blender tool server not yet connected */
    needs: [
      { id: 'blender', plugin: 'builtin-skills', title: 'Blender', description: 'the 3D suite the Blender skills drive (renders, models, GLB exports)', homepage: 'https://www.blender.org', required: false, server: false, found: true, path: '/opt/blender-4.5/blender', via: 'located', version: 'Blender 4.5.3 LTS', methods: [{ id: 'flatpak', title: 'Flatpak (Flathub)', setup: [['flatpak', 'remote-add', '--user', '--if-not-exists', 'flathub', 'https://dl.flathub.org/repo/flathub.flatpakrepo']], argv: ['flatpak', 'install', '--user', '-y', '--noninteractive', 'flathub', 'org.blender.Blender'], available: true }] },
      { id: 'blender-mcp', plugin: 'builtin-skills', title: 'Blender tool server', description: 'lets agents drive a running Blender through tools (MCP)', homepage: 'https://github.com/ahujasid/mcp-for-blender', required: false, server: true, found: false, methods: [
        { id: 'addon', scope: 'need.install:0123456789abcdef', title: 'Install the Blender add-on and connect', env: { BLENDERMCP_ADDONS_DIR: ['blender', '--background', '--factory-startup', '--python-expr', "import bpy; print('BLENDERMCP_ADDONS_DIR=' + bpy.utils.user_resource('SCRIPTS', path='addons', create=True))"] }, argv: ['uvx', 'mcp-for-blender@2.2.0', 'install-addon'], connect: 'adds the "blender" tool server (uvx mcp-for-blender@2.2.0) to your configuration', note: 'then in Blender enable the add-on and click Connect in the BlenderMCP tab', available: true },
        { id: 'connect', title: 'Connect only (the add-on is already installed)', connect: 'adds the "blender" tool server (uvx mcp-for-blender@2.2.0) to your configuration', available: true }] },
      { id: 'rea', plugin: 'builtin-skills', title: 'REA', description: 'the reverse-engineering workbench\'s command line (rea)', homepage: 'https://github.com/morluto/rea', required: false, server: false, found: false, methods: [{ id: 'npm', title: 'npm (global)', argv: ['npm', 'install', '-g', 'rea-agents@6.7.0'], available: false, reason: 'needs Node.js first' }] },
      { id: 'uv', plugin: 'builtin-skills', title: 'uv', description: 'the Python tool runner that starts the Blender tool server (uvx)', required: false, server: false, found: true, path: '/home/me/.local/bin/uv', via: 'path', methods: [] },
    ],
  };
  G.SLPLUGINS = catalogue;

  /* the reference page: an in-memory SL.api for the plugin routes (the shipped page has the real one) */
  const SL = G.SL; if (!SL || SL.api) return;
  const copy = x => JSON.parse(JSON.stringify(x));
  const db = copy(catalogue);
  const ok = data => Promise.resolve({ ok: true, status: 200, data: copy(data) });
  const none = () => Promise.resolve({ ok: false, status: 404, code: 'not_found', message: 'not served by the reference page' });
  const entry = id => db.plugins.find(p => p.id === id);
  const decide = (p, on, layer) => { p.enabled = !!on; p.layer = layer; p.state = p.category === 'interface' ? (on ? 'on' : 'off') : 'restart'; p.reason = p.state === 'restart' ? 'applies when the session starts again' : ''; db.restart = db.plugins.some(x => x.state === 'restart'); };
  SL.api = {
    tab: id => '/api/sessions/' + encodeURIComponent(String(id)), seg: s => encodeURIComponent(String(s == null ? '' : s)),
    get: () => none(), post: () => none(), del: () => none(),
    plugins: () => ok(db),
    setPlugin(id, body) {
      const p = entry(id); if (!p) return none(); if (p.core) return Promise.resolve({ ok: false, status: 409, code: 'core', message: p.title + ' is always on' });
      if (body && typeof body.enabled === 'boolean') decide(p, body.enabled, body.scope === 'project' ? 'project' : 'user');
      if (body && body.config) p.config = Object.assign({}, p.config, body.config);
      return ok({ plugin: p, restart: db.restart });
    },
    setProfile(profile) { if (!db.profiles.some(x => x.id === profile)) return none(); db.profile = profile; return ok(db); },
    needs: () => ok({ needs: db.needs }),
    locateNeed(id, path) { const n = db.needs.find(x => x.id === id); if (!n || n.server) return none(); Object.assign(n, { found: true, path: String(path), via: 'located' }); return ok(n); },
    forgetNeed(id) { const n = db.needs.find(x => x.id === id); if (!n) return none(); Object.assign(n, { found: false, path: '', via: '', version: '' }); return ok(n); },
    installNeed(id, method) { const n = db.needs.find(x => x.id === id); if (!n) return none(); Object.assign(n, { found: true, via: n.server ? 'config' : 'path', install: { method, running: false, output: 'done\n' } }); return ok(n); },
    resetPlugin(id) { const p = entry(id); if (!p) return none(); decide(p, p.default, 'profile'); return ok({ plugin: p, restart: db.restart }); },
  };
})(window);

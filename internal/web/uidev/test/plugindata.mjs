// plugindata.mjs: the plugin catalogue of the node tests (fixtures/plugins.js) and its in-memory routes.
import fs from 'node:fs';
import path from 'node:path';
import vm from 'node:vm';
import { fileURLToPath } from 'node:url';

const here = path.dirname(fileURLToPath(import.meta.url));

/** The catalogue and its in-memory routes: {catalogue, api} where api has the plugins, setPlugin, setProfile and resetPlugin of SL.api,
 *  each resolving {ok, status, data}. Each call gives a fresh copy. */
export function pluginsApi(file = path.join(here, 'fixtures', 'plugins.js')) {
  const sb = { SL: {} }; sb.window = sb; vm.createContext(sb);
  vm.runInContext(fs.readFileSync(file, 'utf8'), sb, { filename: 'plugins.js' });
  return { catalogue: JSON.parse(JSON.stringify(sb.SLPLUGINS)), api: sb.SL.api };
}

// npm ships its own node_modules, so package.json overrides do not replace
// these copies. Keep local Builder tests and the production image in sync.
import assert from 'node:assert/strict';
import {rmSync} from 'node:fs';
import {createRequire} from 'node:module';
import {dirname, join} from 'node:path';

const root = createRequire(import.meta.url);
const manifest = join(import.meta.dirname, 'node_modules', 'npm', 'package.json');
assert.equal(root.resolve('npm/package.json'), manifest);
const cli = createRequire(manifest);
const bundled = join(dirname(manifest), 'node_modules');
const versions = root('./package.json').dependencies;
assert.equal(root(manifest).version, versions.npm);

// pacote requires the Node stream API in tar 7. Track npm/cli#10404 for tar 8.
for (const name of ['glob', 'minimatch', 'tar', 'undici', 'ip-address']) {
  rmSync(join(bundled, name), {recursive: true, force: true});
  assert.equal(cli.resolve(name), root.resolve(name));
  assert.equal(root('./node_modules/' + name + '/package.json').version, versions[name]);
  cli(name);
}

// Only npm init uses promzard. Builder installs locked projects and never
// scaffolds new packages. There is no patched release of promzard yet.
rmSync(join(bundled, 'promzard'), {recursive: true, force: true});
assert.throws(() => cli.resolve('promzard'), {code: 'MODULE_NOT_FOUND'});

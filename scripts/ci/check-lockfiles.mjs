// Only check the projects installed by CI. Uploaded Worker fixtures exercise
// a separate contract that can require explicit registry URLs.
import { readFileSync } from 'node:fs';

for (const directory of ['.', 'workers/builder', 'workers/runtime']) {
  const file = directory + '/package-lock.json';
  const { packages } = JSON.parse(readFileSync(file, 'utf8'));
  for (const [name, pkg] of Object.entries(packages)) {
    if (!name || pkg.link || pkg.inBundle) continue;
    if (pkg.resolved || !pkg.integrity) {
      throw new Error(file + ': ' + name + ' must retain integrity and omit registry URLs');
    }
  }
}

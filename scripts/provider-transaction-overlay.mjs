#!/usr/bin/env node
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..')
const providerDir = path.join(root, 'upstream', 'magpie', 'internal', 'provider')
const groupPath = path.join(providerDir, 'group.go')
const marker = 'func PinGroup(id string, on bool) error {\n'
const original = fs.readFileSync(groupPath, 'utf8')
if (original.split(marker).length !== 2) throw new Error('Pinned PinGroup implementation changed; review the transaction overlay')

const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'kettu-provider-transaction-'))
const patchedGroup = path.join(dir, 'group.go')
const overlay = { Replace: { [groupPath]: patchedGroup } }
let injected = '\tlearnMu.Lock()\n\tdefer learnMu.Unlock()\n'
if (process.argv.includes('--test')) {
  const testPath = path.join(providerDir, 'picks_only_test.go')
  const testReplacement = path.join(dir, 'picks_only_test.go')
  const tests = fs.readFileSync(testPath, 'utf8')
  if (!tests.includes('"slices"') || !tests.includes('"testing"') || tests.includes('providerTransactionTestHook')) {
    throw new Error('Pinned provider test imports changed; review the transaction overlay test')
  }
  injected += '\tproviderTransactionTestHook()\n'
  overlay.Replace[testPath] = testReplacement
  const regression = `
var providerTransactionTestHook = func() {}

func TestPinnedGroupAndBackgroundModelCommitShareTransaction(t *testing.T) {
\toneHome(t)
\tif err := store(file{
\t\tProviders: []Provider{{ID: "saved", Models: []string{"gone", "kept"}}},
\t\tGroups: []Group{{ID: "demo", Name: "Demo"}},
\t}); err != nil { t.Fatal(err) }
\tentered, release := make(chan struct{}), make(chan struct{})
\tproviderTransactionTestHook = func() { close(entered); <-release }
\tdefer func() { providerTransactionTestHook = func() {} }()
\tpinned := make(chan error, 1)
\tgo func() { pinned <- PinGroup("demo", true) }()
\t<-entered
\trefreshed := make(chan error, 1)
\tgo func() { _, err := dropGonePicks("saved", map[string]bool{"gone": true, "kept": true}, map[string]bool{"kept": true}); refreshed <- err }()
\tselect {
\tcase err := <-refreshed:
\t\tclose(release)
\t\t<-pinned
\t\tt.Fatalf("background model commit bypassed the PinGroup transaction: %v", err)
\tcase <-time.After(20 * time.Millisecond):
\t}
\tclose(release)
\tfor _, result := range []<-chan error{pinned, refreshed} {
\t\tselect {
\t\tcase err := <-result:
\t\t\tif err != nil { t.Fatal(err) }
\t\tcase <-time.After(time.Second):
\t\t\tt.Fatal("provider transaction did not drain")
\t\t}
\t}
\tf, err := read()
\tif err != nil || len(f.Providers) != 1 || !slices.Equal(f.Providers[0].Models, []string{"kept"}) || len(f.Groups) != 1 || !f.Groups[0].Pinned {
\t\tt.Fatalf("concurrent refresh and pin lost a store update: providers=%+v groups=%+v err=%v", f.Providers, f.Groups, err)
\t}
}
`
  const imports = tests.includes('"time"') ? tests : tests.replace(/import \(([^]*?)\)/, (_, block) => `import (${block}\n\t"time"\n)`)
  fs.writeFileSync(testReplacement, imports + regression)
}
fs.writeFileSync(patchedGroup, original.replace(marker, marker + injected))
const overlayPath = path.join(dir, 'overlay.json')
fs.writeFileSync(overlayPath, JSON.stringify(overlay))
process.stdout.write(overlayPath)

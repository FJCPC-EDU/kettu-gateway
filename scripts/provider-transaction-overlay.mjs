#!/usr/bin/env node
import fs from 'node:fs'
import os from 'node:os'
import path from 'node:path'
import { fileURLToPath } from 'node:url'

const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..')
const providerDir = path.join(root, 'upstream', 'magpie', 'internal', 'provider')
function replaceOnce(source, before, after) {
  if (source.split(before).length !== 2) throw new Error(`Pinned provider source changed near ${before.trim()}; review the overlay`)
  return source.replace(before, after)
}

const groupPath = path.join(providerDir, 'group.go')
const storePath = path.join(providerDir, 'provider.go')
const autoListPath = path.join(providerDir, 'autolist.go')
const marker = 'func PinGroup(id string, on bool) error {\n'
const original = fs.readFileSync(groupPath, 'utf8')
let store = fs.readFileSync(storePath, 'utf8')
// The upstream history lock already guards replacement. Reject a full-file
// write based on a generation another writer has since replaced.
store = replaceOnce(store, 'type file struct {\n', 'type file struct {\n\tkettuRevision uint64\n')
store = replaceOnce(store, 'var fileReads atomic.Int64', 'var fileReads atomic.Int64\nvar kettuStoreRevision atomic.Uint64')
store = replaceOnce(store, 'fileReads.Add(1)\n\tvar f file', 'fileReads.Add(1)\n\trevision := kettuStoreRevision.Load() + 1\n\tf := file{kettuRevision: revision}')
store = replaceOnce(store, 'f = file{}\n\t\tif err := json.Unmarshal(bak, &f);', 'f = file{kettuRevision: revision}\n\t\tif err := json.Unmarshal(bak, &f);')
store = replaceOnce(store, 'histMu.Lock()\n\twas, known := storedNow()', 'histMu.Lock()\n\tif f.kettuRevision != 0 && f.kettuRevision != kettuStoreRevision.Load()+1 {\n\t\thistMu.Unlock()\n\t\treturn errors.New("providers changed during this operation; retry it")\n\t}\n\twas, known := storedNow()')
store = replaceOnce(store, '\n\tif known {\n\t\trecordGroups(was.Groups, f.Groups)', '\n\tkettuStoreRevision.Add(1)\n\tif known {\n\t\trecordGroups(was.Groups, f.Groups)')

const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'kettu-provider-transaction-'))
const patchedGroup = path.join(dir, 'group.go')
const patchedStore = path.join(dir, 'provider.go')
const patchedAutoList = path.join(dir, 'autolist.go')
const overlay = { Replace: { [groupPath]: patchedGroup, [storePath]: patchedStore, [autoListPath]: patchedAutoList } }
fs.writeFileSync(patchedStore, store)
// Auto-include computes its new set before its final read. Use the same
// revision check for the snapshot actually used in that calculation.
let autoList = fs.readFileSync(autoListPath, 'utf8')
const matching = 'func takeMatching(id string, isNew func(string) bool, stamps stampMode) ([]string, error) {\n'
autoList = replaceOnce(autoList, matching, matching + '\trevision := kettuStoreRevision.Load() + 1\n')
autoList = replaceOnce(autoList, '\tf.stamps = stamps\n\tif err := store(f);', '\tf.kettuRevision = revision\n\tf.stamps = stamps\n\tif err := store(f);')
fs.writeFileSync(patchedAutoList, autoList)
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
\t\tt.Fatal("concurrent refresh and pin lost a store update")
\t}
}

func TestProviderStoreRejectsStaleSnapshot(t *testing.T) {
\toneHome(t)
\tif err := store(file{Providers: []Provider{{ID: "saved", Models: []string{"gone", "kept"}}}}); err != nil { t.Fatal(err) }
\tstale, err := read()
\tif err != nil { t.Fatal(err) }
\tstale.Providers[0].Name = "new name"
\tif _, err := dropGonePicks("saved", map[string]bool{"gone": true}, map[string]bool{"kept": true}); err != nil { t.Fatal(err) }
\tif err := store(stale); err == nil || err.Error() != "providers changed during this operation; retry it" { t.Fatalf("expected a stale-write conflict, got %v", err) }
\tf, err := read()
\tif err != nil || len(f.Providers) != 1 || !slices.Equal(f.Providers[0].Models, []string{"kept"}) { t.Fatal("stale write restored a delisted model") }
}
`
  const imports = tests.includes('"time"') ? tests : tests.replace(/import \(([^]*?)\)/, (_, block) => `import (${block}\n\t"time"\n)`)
  fs.writeFileSync(testReplacement, imports + regression)
}
fs.writeFileSync(patchedGroup, original.replace(marker, marker + injected))
const overlayPath = path.join(dir, 'overlay.json')
fs.writeFileSync(overlayPath, JSON.stringify(overlay))
process.stdout.write(overlayPath)

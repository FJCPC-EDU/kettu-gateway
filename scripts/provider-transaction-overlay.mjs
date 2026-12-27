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
const modelsPath = path.join(providerDir, 'models.go')
const marker = 'func PinGroup(id string, on bool) error {\n'
const original = fs.readFileSync(groupPath, 'utf8')
let store = fs.readFileSync(storePath, 'utf8')
// The upstream history lock already guards replacement. Reject a full-file
// write based on a generation another writer has since replaced.
store = replaceOnce(store, 'type file struct {\n', 'type file struct {\n\tkettuRevision uint64\n\n')
store = replaceOnce(store, 'var fileReads atomic.Int64', 'var fileReads atomic.Int64\nvar kettuStoreRevision atomic.Uint64')
store = replaceOnce(store, 'fileReads.Add(1)\n\tvar f file', 'fileReads.Add(1)\n\trevision := kettuStoreRevision.Load() + 1\n\tf := file{kettuRevision: revision}')
store = replaceOnce(store, 'f = file{}\n\t\tif err := json.Unmarshal(bak, &f);', 'f = file{kettuRevision: revision}\n\t\tif err := json.Unmarshal(bak, &f);')
store = replaceOnce(store, 'func store(f file) error {\n', `func store(f file) error { return storeRebased(f, nil) }

// Only an already observed, local pick change can be reapplied here.
// Reapply runs under the replacement lock, without network I/O or retries.
func storeRebased(f file, reapply func(*file) bool) error {
`)
const normalize = `\t// a group as it was read has the models its patterns matched then
\t// among its members: they are found again each time, never written
\tf.Groups = slices.Clone(f.Groups)
\tfor i := range f.Groups {
\t\tf.Groups[i] = f.Groups[i].stored()
\t}
\tf.SearchesSet = f.SearchesSet || len(f.Searches) > 0
\t// whatever this magpie writes is from after the carry (CarryNativeFetch)
\tf.NativeFetchCarried = true
`
store = replaceOnce(store, normalize, '')
store = replaceOnce(store, 'histMu.Lock()\n\twas, known := storedNow()', `histMu.Lock()
\tif f.kettuRevision != 0 && f.kettuRevision != kettuStoreRevision.Load()+1 {
\t\tif reapply == nil {
\t\t\thistMu.Unlock()
\t\t\treturn errors.New("providers changed during this operation; retry it")
\t\t}
\t\tvar err error
\t\tf, err = read()
\t\tif err != nil {
\t\t\thistMu.Unlock()
\t\t\treturn err
\t\t}
\t\tif !reapply(&f) {
\t\t\thistMu.Unlock()
\t\t\treturn nil
\t\t}
\t}
${normalize}\twas, known := storedNow()`)
store = replaceOnce(store, '\n\tif known {\n\t\trecordGroups(was.Groups, f.Groups)', '\n\tkettuStoreRevision.Add(1)\n\tif known {\n\t\trecordGroups(was.Groups, f.Groups)')

let models = fs.readFileSync(modelsPath, 'utf8')
models = replaceOnce(models, `\tif len(before) == 0 {
\t\t// nothing to drop against, but a pick set aside comes back
\t\tif now := liveIDs(p.ID); len(now) > 0 && len(p.Delisted) > 0 {
\t\t\tif _, derr := dropGonePicks(p.ID, nil, now); derr != nil {
\t\t\t\tlog.Println(p.ID + ": " + derr.Error())
\t\t\t}
\t\t}
\t\treturn ms, nil, before, nil
\t}
`, '')
models = replaceOnce(models, `\tdropped, derr := dropGonePicks(p.ID, before, now)
\tif derr != nil {
\t\tlog.Println(p.ID + ": " + derr.Error())
\t}
\treturn ms, dropped, before, nil`, `\t// Without a prior list there is nothing to drop, but we can still relist.
\tdropped, err := dropGonePicks(p.ID, before, now)
\treturn ms, dropped, before, err`)
const commitPicks = '\tif err := storeRebased(f, apply); err != nil {\n'
models = replaceOnce(models, `\ti := slices.IndexFunc(f.Providers, func(q Provider) bool { return q.ID == id })
\tif i < 0 {
\t\treturn nil, nil
\t}
\tq := &f.Providers[i]
\tvar kept, dropped []string`, `\tvar dropped []string
\tapply := func(f *file) bool {
\t\tvar changed bool
\t\tdropped, changed = applyFetchedPicks(f, id, before, now)
\t\tf.stamps = stampKept // a list fetched: the user edited nothing
\t\treturn changed
\t}
\tif !apply(&f) {
\t\treturn nil, nil
\t}
${commitPicks}\t\treturn nil, err
\t}
\treturn dropped, nil
}

func applyFetchedPicks(f *file, id string, before, now map[string]bool) ([]string, bool) {
\ti := slices.IndexFunc(f.Providers, func(q Provider) bool { return q.ID == id })
\tif i < 0 {
\t\treturn nil, false
\t}
\tq := &f.Providers[i]
\tvar kept, dropped []string`)
models = replaceOnce(models, `\tback := relistPicks(q, now)
\tif len(dropped) == 0 && !back {
\t\treturn nil, nil
\t}
`, '')
models = replaceOnce(models, `\tswitch {
\tcase len(q.Models) > 0 || len(q.Delisted) == 0:`, `\t// Restore returning picks after removing the gone ones, not before.
\tif back := relistPicks(q, now); len(dropped) == 0 && !back {
\t\treturn nil, false
\t}
\tswitch {
\tcase len(q.Models) > 0 || len(q.Delisted) == 0:`)
models = replaceOnce(models, `\t// a list fetched: the user edited nothing (edited.go)
\treturn dropped, storeKept(f)`, '\treturn dropped, true')

const dir = fs.mkdtempSync(path.join(os.tmpdir(), 'kettu-provider-transaction-'))
const patchedGroup = path.join(dir, 'group.go')
const patchedStore = path.join(dir, 'provider.go')
const patchedAutoList = path.join(dir, 'autolist.go')
const patchedModels = path.join(dir, 'models.go')
const overlay = { Replace: { [groupPath]: patchedGroup, [storePath]: patchedStore, [autoListPath]: patchedAutoList, [modelsPath]: patchedModels } }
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
  models = replaceOnce(models, commitPicks, '\tproviderPickCommitTestHook()\n' + commitPicks)
  const refreshTests = `
var providerPickCommitTestHook = func() {}

func TestRefetchTakingCommitsPicksWithSaveGroup(t *testing.T) {
\tp, requests := providerRefreshFixture(t)
\tgroup := Group{ID: "demo", Name: "Before refresh", Match: []string{"kept*"}}
\tif err := SaveGroup(group); err != nil { t.Fatal(err) }
\tgroup.Name = "Edited during refresh"
\tproviderPickCommitTestHook = func() {
\t\tif ids := liveIDs(p.ID); ids["gone"] || !ids["back"] {
\t\t\tt.Fatalf("hook ran before fetched catalog was replaced: %v", ids)
\t\t}
\t\tif err := SaveGroup(group); err != nil { t.Fatal(err) }
\t}
\tt.Cleanup(func() { providerPickCommitTestHook = func() {} })
\tms, dropped, taken, err := p.RefetchTaking(context.Background())
\tif err != nil || len(ms) == 0 || !slices.Equal(dropped, []string{"gone"}) || len(taken) != 0 || requests.Load() != 2 {
\t\tt.Fatalf("refresh: models=%d, dropped=%v, taken=%v, err=%v, requests=%d", len(ms), dropped, taken, err, requests.Load())
\t}
\tcheck := func() {
\t\tt.Helper()
\t\tf, err := read()
\t\tif err != nil { t.Fatal(err) }
\t\tif len(f.Groups) != 1 || f.Groups[0].Name != group.Name { t.Fatalf("lost normal group save: %v", f.Groups) }
\t\tq := f.Providers[0]
\t\tif !slices.Equal(q.Models, []string{"kept", "back"}) || !slices.Equal(q.Delisted, []string{"gone"}) || !q.Edited.Equal(p.Edited) {
\t\t\tt.Fatalf("stored models=%v, delisted=%v, stamp kept=%v", q.Models, q.Delisted, q.Edited.Equal(p.Edited))
\t\t}
\t}
\tcheck()
\tproviderPickCommitTestHook = func() { t.Fatal("identical refresh tried to commit the same pick changes") }
\tms, dropped, taken, err = p.RefetchTaking(context.Background())
\tif err != nil || len(ms) == 0 || len(dropped) != 0 || len(taken) != 0 || requests.Load() != 3 {
\t\tt.Fatalf("identical refresh: models=%d, dropped=%v, taken=%v, err=%v, requests=%d", len(ms), dropped, taken, err, requests.Load())
\t}
\tcheck()
}

func TestRefetchTakingReportsPickWriteFailure(t *testing.T) {
\tp, requests := providerRefreshFixture(t)
\tproviderPickCommitTestHook = func() {
\t\t// An isolated directory where the required backup must be written makes
\t\t// the real store fail, without modifying providers.json itself.
\t\tbak := Path() + ".bak"
\t\tif err := os.Remove(bak); err != nil && !os.IsNotExist(err) { t.Fatal(err) }
\t\tif err := os.Mkdir(bak, 0o700); err != nil { t.Fatal(err) }
\t}
\tt.Cleanup(func() { providerPickCommitTestHook = func() {} })
\t_, dropped, taken, err := p.RefetchTaking(context.Background())
\tif err == nil || !strings.Contains(err.Error(), ".bak") || len(dropped) != 0 || len(taken) != 0 || requests.Load() != 2 {
\t\tt.Fatalf("failed refresh: dropped=%v, taken=%v, err=%v, requests=%d", dropped, taken, err, requests.Load())
\t}
\tf, err := read()
\tif err != nil { t.Fatal(err) }
\tq := f.Providers[0]
\tif !slices.Equal(q.Models, []string{"gone", "kept"}) || !slices.Equal(q.Delisted, []string{"back"}) {
\t\tt.Fatalf("failed store changed the picks: models=%v, delisted=%v", q.Models, q.Delisted)
\t}
}

func providerRefreshFixture(t *testing.T) (Provider, *atomic.Int32) {
\tt.Helper()
\toneHome(t)
\tvar requests atomic.Int32
\tsrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
\t\tif r.URL.Path != "/v1/models" { http.NotFound(w, r); return }
\t\tother := "back"
\t\tif requests.Add(1) == 1 { other = "gone" }
\t\tdata := []map[string]string{{"id": "kept"}, {"id": other}}
\t\t_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data})
\t}))
\tt.Cleanup(srv.Close)
\tif err := Save(Provider{ID: "relay", Name: "Relay", Key: "fixture", Chat: srv.URL + "/v1"}); err != nil { t.Fatal(err) }
\tp, err := Find("relay")
\tif err != nil { t.Fatal(err) }
\tif _, _, _, err := p.RefetchTaking(context.Background()); err != nil { t.Fatal(err) }
\tf, err := read()
\tif err != nil { t.Fatal(err) }
\tf.Providers[0].Models = []string{"gone", "kept"}
\tf.Providers[0].Delisted = []string{"back"}
\tif err := store(f); err != nil { t.Fatal(err) }
\tf, err = read()
\tif err != nil { t.Fatal(err) }
\treturn f.Providers[0], &requests
}
`
  fs.writeFileSync(testReplacement, imports.replace('import (\n', 'import (\n\t"os"\n\t"sync/atomic"\n') + regression + refreshTests)
}
fs.writeFileSync(patchedModels, models)
fs.writeFileSync(patchedGroup, replaceOnce(original, marker, marker + injected))
const overlayPath = path.join(dir, 'overlay.json')
fs.writeFileSync(overlayPath, JSON.stringify(overlay))
process.stdout.write(overlayPath)

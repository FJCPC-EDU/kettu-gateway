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
store = replaceOnce(store, 'type file struct {\n', `type file struct {
\tkettuRevision uint64

\t// The fetched catalog can advance even when a pick update cannot be saved.
\t// Keep the comparison list in the same generation as the saved picks.
\tKettuAppliedLists map[string][]string \`json:"kettuAppliedLists,omitempty"\`

`)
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
const pruneApplied = `\tif len(f.KettuAppliedLists) > 0 {
\t\tpresent := make(map[string]bool, len(f.Providers))
\t\tfor _, q := range f.Providers {
\t\t\tpresent[q.ID] = true
\t\t}
\t\tfor id := range f.KettuAppliedLists {
\t\t\tif !present[id] {
\t\t\t\tdelete(f.KettuAppliedLists, id)
\t\t\t}
\t\t}
\t}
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
${normalize}${pruneApplied}\twas, known := storedNow()`)
store = replaceOnce(store, '\n\tif known {\n\t\trecordGroups(was.Groups, f.Groups)', '\n\tkettuStoreRevision.Add(1)\n\tif known {\n\t\trecordGroups(was.Groups, f.Groups)')

let models = fs.readFileSync(modelsPath, 'utf8')
const refetchStart = models.indexOf('\tms, dropped, before, err := p.refetch(ctx)')
const refetchEnd = models.indexOf('// liveIDs are the ids')
if (refetchStart < 0 || refetchEnd <= refetchStart) throw new Error('Pinned RefetchTaking source changed; review the overlay')
models = replaceOnce(models, models.slice(refetchStart, refetchEnd), `\tms, dropped, taken, _, err = p.kettuRefetch(ctx)
\treturn ms, dropped, taken, err
}

func (p Provider) refetch(ctx context.Context) ([]catalog.Model, []string, map[string]bool, error) {
\tms, dropped, _, before, err := p.kettuRefetch(ctx)
\treturn ms, dropped, before, err
}

func (p Provider) kettuRefetch(ctx context.Context) (ms []catalog.Model, dropped, taken []string, before map[string]bool, err error) {
\tctx = p.ownRequests(ctx, probelog.KindList)
\tif p.IsPlugin() {
\t\tpluginBefore := plugin.Cached()
\t\tms, err = p.fetch(ctx)
\t\tif err != nil {
\t\t\treturn ms, nil, nil, nil, err
\t\t}
\t\treturn ms, dropGonePluginPicks(pluginBefore, plugin.Cached())[p.ID], nil, nil, nil
\t}
\tif !p.ownList() {
\t\tms, err = p.fetch(ctx)
\t\treturn ms, nil, nil, nil, err
\t}
\t// Only refreshes of this same provider wait for one another. Other
\t// providers and all local saves can proceed while the vendor is asked.
\trelease, err := kettuLockRefresh(ctx, p.ID)
\tif err != nil {
\t\treturn nil, nil, nil, nil, err
\t}
\tdefer release()
\tif p.takesNewBedrock() {
\t\t// Bedrock has no remote list to drop by. Its own PickedFrom advances
\t\t// only when the matching picks are saved, so a failure is retryable.
\t\tfor _, id := range p.PickedFrom {
\t\t\tif before == nil {
\t\t\t\tbefore = make(map[string]bool)
\t\t\t}
\t\t\tbefore[id] = true
\t\t}
\t\tms, err = p.fetch(ctx)
\t\tif err != nil {
\t\t\treturn ms, nil, nil, before, err
\t\t}
\t\ttaken, err = takeMatching(p.ID, func(q *Provider, id string) bool {
\t\t\treturn !slices.Contains(q.PickedFrom, id)
\t\t}, stampKept)
\t\treturn ms, nil, taken, before, err
\t}
\tlast, err := kettuSeedAppliedList(p.ID)
\tif err != nil {
\t\treturn nil, nil, nil, nil, err
\t}
\tbefore = make(map[string]bool, len(last))
\tfor _, id := range last {
\t\tbefore[id] = true
\t}
\tmarks := keyMarks(p.ID)
\tms, err = p.fetch(ctx)
\tif err != nil {
\t\treturn ms, nil, nil, before, err
\t}
\trefreshKeyModels(p.ID, marks, keyMarks(p.ID))
\tif p.listsDecisions() {
\t\tif _, derr := p.fetchDecide(p.Via(ctx)); derr != nil {
\t\t\tlog.Println(p.ID + ": " + derr.Error())
\t\t}
\t}
\tnow := kettuLiveIDs(p.ID)
\tif len(now) == 0 {
\t\treturn ms, nil, nil, before, nil
\t}
\tdropped, taken, err = p.kettuApplyList(last, now)
\treturn ms, dropped, taken, before, err
}

`)
models = replaceOnce(models, 'func liveIDs(id string) map[string]bool {\n', `func liveIDs(id string) map[string]bool {
\treturn modelIDsOf(id).ids(kettuLiveIDs(id))
}

// Store vendor IDs, not user aliases. Apply today's aliases to both sides
// of a comparison so a renamed model is not a new or removed model.
func kettuLiveIDs(id string) map[string]bool {
`)
models = replaceOnce(models, `\t// picks are of the ids the user lists them by (SetModelID), and of a
\t// relay's effort families (effort_variants.go)
\tout = modelIDsOf(id).ids(out)
`, '')
const commitPicks = '\treturn storeRebased(f, apply)\n'
models = replaceOnce(models, `\tlearnMu.Lock()
\tdefer learnMu.Unlock()
\tf, err := read()
\tif err != nil {
\t\treturn nil, err
\t}
\ti := slices.IndexFunc(f.Providers, func(q Provider) bool { return q.ID == id })
\tif i < 0 {
\t\treturn nil, nil
\t}
\tq := &f.Providers[i]
\tvar kept, dropped []string`, `\tvar dropped []string
\terr := kettuCommitPicks(id, stampKept, func(_ *file, q *Provider) bool {
\t\tdropped = nil
\t\tif q == nil {
\t\t\treturn false
\t\t}
\t\tvar changed bool
\t\tdropped, changed = applyFetchedPicks(q, before, now)
\t\treturn changed
\t})
\tif err != nil {
\t\treturn nil, err
\t}
\treturn dropped, nil
}

func applyFetchedPicks(q *Provider, before, now map[string]bool) ([]string, bool) {
\tvar kept, dropped []string`)
models = replaceOnce(models, '\t\tif before[m] && !now[m] {', '\t\tif before[m] && !now[m] && !q.typedByHand(m) {')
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
let autoList = fs.readFileSync(autoListPath, 'utf8')
autoList = replaceOnce(autoList, ')\n\n// MinRefreshEvery', ')\n\nvar providerPickCommitTestHook = func() {}\n\n// MinRefreshEvery')
autoList = replaceOnce(autoList, 'takeMatching(id, func(string) bool { return true }, stampEdits)', 'takeMatching(id, func(*Provider, string) bool { return true }, stampEdits)')
const matching = 'func takeMatching(id string, isNew func(string) bool, stamps stampMode) ([]string, error) {\n'
autoList = replaceOnce(autoList, matching + `\tp, err := Find(id)
\tif err != nil {
\t\treturn nil, err
\t}
`, `func takeMatching(id string, isNew func(*Provider, string) bool, stamps stampMode) ([]string, error) {
\tp, err := Find(id)
\tif err != nil {
\t\treturn nil, err
\t}
\tavail := p.Available()
\tvar taken []string
\terr = kettuCommitPicks(id, stamps, func(_ *file, q *Provider) bool {
\t\ttaken = nil
\t\tif q == nil {
\t\t\treturn false
\t\t}
\t\ttaken = applyMatching(q, avail, isNew)
\t\treturn len(taken) != 0
\t})
\tif err != nil {
\t\treturn nil, err
\t}
\treturn taken, nil
}

// applyMatching uses the fetched availability but the picks and rules of
// the file being committed, including any models just restored to it.
func applyMatching(q *Provider, avail []catalog.Model, isNew func(*Provider, string) bool) []string {
`)
autoList = replaceOnce(autoList, 'for _, r := range p.AutoInclude {', 'for _, r := range q.AutoInclude {')
autoList = replaceOnce(autoList, `\tif len(res) == 0 {
\t\treturn nil, nil
\t}
\tvar served []string
\tfor _, m := range p.Exposed() {
\t\tserved = append(served, m.ID)
\t}
\tavail := p.Available()`, `\tif len(res) == 0 {
\t\treturn nil
\t}
\tvar served []string
\tp := normalize(*q)
\tfor _, m := range p.ExposedOf(avail) {
\t\tserved = append(served, m.ID)
\t}
\tfor _, id := range q.Models {
\t\tif q.typedByHand(id) && !slices.Contains(served, id) {
\t\t\tserved = append(served, id)
\t\t}
\t}`)
autoList = replaceOnce(autoList, 'if !isNew(m.ID) ||', 'if !isNew(q, m.ID) ||')
autoList = replaceOnce(autoList, `\tif len(taken) == 0 {
\t\treturn nil, nil
\t}
\tlearnMu.Lock()
\tdefer learnMu.Unlock()
\tf, err := read()
\tif err != nil {
\t\treturn nil, err
\t}
\ti := slices.IndexFunc(f.Providers, func(q Provider) bool { return q.ID == id })
\tif i < 0 {
\t\treturn nil, nil
\t}
\tq := &f.Providers[i]`, `\tif len(taken) == 0 {
\t\treturn nil
\t}`)
autoList = replaceOnce(autoList, `\tf.stamps = stamps
\tif err := store(f); err != nil {
\t\treturn nil, err
\t}
\treturn taken, nil
}
`, `\treturn taken
}

// kettuCommitPicks is a local transaction shared by delisting and auto-include.
// Reapply, if needed, runs once on the latest provider under the store lock.
func kettuCommitPicks(id string, stamps stampMode, edit func(*file, *Provider) bool) error {
\tlearnMu.Lock()
\tdefer learnMu.Unlock()
\tf, err := read()
\tif err != nil {
\t\treturn err
\t}
\tapply := func(f *file) bool {
\t\tvar q *Provider
\t\tif i := slices.IndexFunc(f.Providers, func(q Provider) bool { return q.ID == id }); i >= 0 {
\t\t\tq = &f.Providers[i]
\t\t}
\t\tif !edit(f, q) {
\t\t\treturn false
\t\t}
\t\tf.stamps = stamps
\t\treturn true
\t}
\t_, hadCheckpoint := f.KettuAppliedLists[id]
\tif !apply(&f) {
\t\treturn nil
\t}
\tif hadCheckpoint {
\t\tproviderPickCommitTestHook()
\t}
${commitPicks}}

// Seed once from the pre-fetch cache (including an empty list). If the
// seed itself cannot be saved, do not replace that cache. Once seeded,
// the checkpoint is advanced only by the commit that applies the picks.
func kettuSeedAppliedList(id string) (last []string, err error) {
\terr = kettuCommitPicks(id, stampKept, func(f *file, q *Provider) bool {
\t\tvar seeded bool
\t\tlast, seeded = f.KettuAppliedLists[id]
\t\tif seeded || q == nil {
\t\t\treturn false
\t\t}
\t\tif f.KettuAppliedLists == nil {
\t\t\tf.KettuAppliedLists = make(map[string][]string)
\t\t}
\t\tlast = kettuListIDs(kettuLiveIDs(id))
\t\tf.KettuAppliedLists[id] = last
\t\treturn true
\t})
\treturn last, err
}

func kettuListIDs(ids map[string]bool) []string {
\tout := make([]string, 0, len(ids))
\tfor id := range ids {
\t\tout = append(out, id)
\t}
\tslices.Sort(out)
\treturn out
}

func (p Provider) kettuApplyList(previous []string, now map[string]bool) (dropped, taken []string, err error) {
\tlatest := kettuListIDs(now)
\t// Decorate the changed list once outside the write transaction. A
\t// restored checkpoint can still be handled using the same local catalog.
\tavailable := sync.OnceValue(p.Available)
\tif !slices.Equal(previous, latest) {
\t\tavailable()
\t}
\terr = kettuCommitPicks(p.ID, stampKept, func(f *file, q *Provider) bool {
\t\tdropped, taken = nil, nil
\t\tlast, seeded := f.KettuAppliedLists[p.ID]
\t\tif q == nil || !seeded {
\t\t\treturn false
\t\t}
\t\tbefore := make(map[string]bool, len(last))
\t\tfor _, id := range last {
\t\t\tbefore[id] = true
\t\t}
\t\taliases := modelIDsOf(p.ID)
\t\tbefore, listed := aliases.ids(before), aliases.ids(now)
\t\tvar changed bool
\t\tdropped, changed = applyFetchedPicks(q, before, listed)
\t\tif slices.Equal(last, latest) {
\t\t\treturn changed
\t\t}
\t\tif len(q.AutoInclude) > 0 {
\t\t\ttaken = applyMatching(q, available(), func(_ *Provider, id string) bool {
\t\t\t\treturn listed[id] && !before[id]
\t\t\t})
\t\t}
\t\tf.KettuAppliedLists[p.ID] = latest
\t\treturn true
\t})
\tif err != nil {
\t\treturn nil, nil, err
\t}
\treturn dropped, taken, nil
}

// Per-provider serialization keeps the fetched catalog and comparison in
// completion order without holding a shared storage lock during a request.
// Entries last only while a caller is waiting or running.
var kettuRefreshes = struct {
\tsync.Mutex
\tbyID map[string]*kettuRefreshSlot
}{byID: make(map[string]*kettuRefreshSlot)}

type kettuRefreshSlot struct {
\tgate chan struct{}
\trefs int
}

func kettuLockRefresh(ctx context.Context, id string) (func(), error) {
\tkettuRefreshes.Lock()
\ts := kettuRefreshes.byID[id]
\tif s == nil {
\t\ts = &kettuRefreshSlot{gate: make(chan struct{}, 1)}
\t\tkettuRefreshes.byID[id] = s
\t}
\ts.refs++
\tkettuRefreshes.Unlock()
\tunref := func() {
\t\tkettuRefreshes.Lock()
\t\ts.refs--
\t\tif s.refs == 0 {
\t\t\tdelete(kettuRefreshes.byID, id)
\t\t}
\t\tkettuRefreshes.Unlock()
\t}
\tselect {
\tcase s.gate <- struct{}{}:
\t\trelease := func() { <-s.gate; unref() }
\t\tif err := ctx.Err(); err != nil {
\t\t\trelease()
\t\t\treturn nil, err
\t\t}
\t\treturn release, nil
\tcase <-ctx.Done():
\t\tunref()
\t\treturn nil, ctx.Err()
\t}
}
`)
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
  autoList = replaceOnce(autoList, commitPicks, '\tproviderPickCommitTestHook()\n' + commitPicks)
  const refreshTests = `
func TestRefetchTakingCommitsPicksWithSaveGroup(t *testing.T) {
\tp, relay := providerRefreshFixture(t)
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
\tif err != nil || len(ms) == 0 || !slices.Equal(dropped, []string{"gone"}) || !slices.Equal(taken, []string{"gpt-new"}) || relay.asked.Load() != 2 {
\t\tt.Fatalf("refresh: models=%d, dropped=%v, taken=%v, err=%v, requests=%d", len(ms), dropped, taken, err, relay.asked.Load())
\t}
\tcheck := func() {
\t\tt.Helper()
\t\tf, err := read()
\t\tif err != nil { t.Fatal(err) }
\t\tif len(f.Groups) != 1 || f.Groups[0].Name != group.Name { t.Fatalf("lost normal group save: %v", f.Groups) }
\t\tq := f.Providers[0]
\t\tif !slices.Equal(q.Models, []string{"gpt-new", "kept", "by-hand", "back"}) || !slices.Equal(q.Delisted, []string{"gone"}) || !q.Edited.Equal(p.Edited) {
\t\t\tt.Fatalf("stored models=%v, delisted=%v, stamp kept=%v", q.Models, q.Delisted, q.Edited.Equal(p.Edited))
\t\t}
\t}
\tcheck()
\tproviderPickCommitTestHook = func() { t.Fatal("identical refresh tried to commit the same pick changes") }
\tms, dropped, taken, err = p.RefetchTaking(context.Background())
\tif err != nil || len(ms) == 0 || len(dropped) != 0 || len(taken) != 0 || relay.asked.Load() != 3 {
\t\tt.Fatalf("identical refresh: models=%d, dropped=%v, taken=%v, err=%v, requests=%d", len(ms), dropped, taken, err, relay.asked.Load())
\t}
\tcheck()
}

func TestRefetchTakingReusesLastAppliedListAfterWriteFailure(t *testing.T) {
\tp, relay := providerRefreshFixture(t)
\t// Also exercise an upgrade: the old fetched file predates the checkpoint.
\tf, err := read()
\tif err != nil { t.Fatal(err) }
\tf.KettuAppliedLists = nil
\tif err := store(f); err != nil { t.Fatal(err) }
\tbak := Path() + ".bak"
\tproviderPickCommitTestHook = func() {
\t\tif liveIDs(p.ID)["gone"] { return } // let the pre-fetch checkpoint seed
\t\t// Fail the real store's backup, not the fetch or its catalog write.
\t\tif err := os.Remove(bak); err != nil && !os.IsNotExist(err) { t.Fatal(err) }
\t\tif err := os.Mkdir(bak, 0o700); err != nil { t.Fatal(err) }
\t\tproviderPickCommitTestHook = func() {}
\t}
\tt.Cleanup(func() { providerPickCommitTestHook = func() {} })
\tfor attempt := int32(2); attempt <= 3; attempt++ {
\t\t_, dropped, taken, err := p.RefetchTaking(context.Background())
\t\tif err == nil || !strings.Contains(err.Error(), ".bak") || len(dropped) != 0 || len(taken) != 0 || relay.asked.Load() != attempt {
\t\t\tt.Fatalf("failed refresh: dropped=%v, taken=%v, err=%v, requests=%d", dropped, taken, err, relay.asked.Load())
\t\t}
\t\tids := liveIDs(p.ID)
\t\tif ids["gone"] || !ids["back"] || !ids["gpt-new"] { t.Fatalf("fetched list was not replaced: %v", ids) }
\t\tf, err := read()
\t\tif err != nil { t.Fatal(err) }
\t\tq := f.Providers[0]
\t\tif !slices.Equal(q.Models, []string{"gone", "kept", "by-hand"}) || !slices.Equal(q.Delisted, []string{"back"}) || !slices.Equal(f.KettuAppliedLists[p.ID], []string{"by-hand", "gone", "kept", "not-picked"}) {
\t\t\tt.Fatalf("failed store consumed changes: models=%v, delisted=%v, checkpoint=%v", q.Models, q.Delisted, f.KettuAppliedLists[p.ID])
\t\t}
\t}
\tif err := os.Remove(bak); err != nil { t.Fatal(err) }
\t_, dropped, taken, err := p.RefetchTaking(context.Background())
\tif err != nil || !slices.Equal(dropped, []string{"gone"}) || !slices.Equal(taken, []string{"gpt-new"}) || relay.asked.Load() != 4 {
\t\tt.Fatalf("repaired refresh: dropped=%v, taken=%v, err=%v, requests=%d", dropped, taken, err, relay.asked.Load())
\t}
\tf, err = read()
\tif err != nil { t.Fatal(err) }
\tq := f.Providers[0]
\tif !slices.Equal(q.Models, []string{"gpt-new", "kept", "by-hand", "back"}) || !slices.Equal(q.Delisted, []string{"gone"}) || !slices.Equal(f.KettuAppliedLists[p.ID], []string{"back", "gpt-new", "kept", "not-picked", "other-new"}) {
\t\tt.Fatalf("repaired store: models=%v, delisted=%v, checkpoint=%v", q.Models, q.Delisted, f.KettuAppliedLists[p.ID])
\t}
}

func TestRefetchTakingRebasesOnLatestRulesAndPicks(t *testing.T) {
\tp, relay := providerRefreshFixture(t)
\tproviderPickCommitTestHook = func() {
\t\tq, err := Find(p.ID)
\t\tif err != nil { t.Fatal(err) }
\t\tq.Models = append(q.Models, "concurrent-manual")
\t\tq.AutoInclude = []string{"other-*"}
\t\tif err := Save(*q); err != nil { t.Fatal(err) }
\t}
\tt.Cleanup(func() { providerPickCommitTestHook = func() {} })
\t_, dropped, taken, err := p.RefetchTaking(context.Background())
\tif err != nil || !slices.Equal(dropped, []string{"gone"}) || !slices.Equal(taken, []string{"other-new"}) || relay.asked.Load() != 2 {
\t\tt.Fatalf("rebased refresh: dropped=%v, taken=%v, err=%v, requests=%d", dropped, taken, err, relay.asked.Load())
\t}
\tf, err := read()
\tif err != nil { t.Fatal(err) }
\tq := f.Providers[0]
\tif !slices.Equal(q.Models, []string{"other-new", "kept", "by-hand", "concurrent-manual", "back"}) || !slices.Equal(q.AutoInclude, []string{"other-*"}) {
\t\tt.Fatalf("rebased store: models=%v, rules=%v", q.Models, q.AutoInclude)
\t}
}

func providerRefreshFixture(t *testing.T) (Provider, *relayList) {
\tt.Helper()
\toneHome(t)
\tr := newRelayList(t, "gone", "kept", "by-hand", "not-picked")
\tif err := Save(Provider{ID: "relay", Name: "Relay", Key: "fixture", Chat: r.srv.URL + "/v1"}); err != nil { t.Fatal(err) }
\trefetchRelay(t, "relay")
\tf, err := read()
\tif err != nil { t.Fatal(err) }
\tf.Providers[0].Models = []string{"gone", "kept", "by-hand"}
\tf.Providers[0].ByHand = []string{"by-hand"}
\tf.Providers[0].Delisted = []string{"back"}
\tf.Providers[0].AutoInclude = []string{"gpt-*"}
\tif err := store(f); err != nil { t.Fatal(err) }
\tf, err = read()
\tif err != nil { t.Fatal(err) }
\tr.set("kept", "back", "gpt-new", "other-new", "not-picked")
\treturn f.Providers[0], r
}
`
  fs.writeFileSync(testReplacement, imports.replace('\t"net/http/httptest"\n', '\t"net/http/httptest"\n\t"os"\n') + regression + refreshTests)
}
fs.writeFileSync(patchedModels, models)
fs.writeFileSync(patchedAutoList, autoList)
fs.writeFileSync(patchedGroup, replaceOnce(original, marker, marker + injected))
const overlayPath = path.join(dir, 'overlay.json')
fs.writeFileSync(overlayPath, JSON.stringify(overlay))
process.stdout.write(overlayPath)

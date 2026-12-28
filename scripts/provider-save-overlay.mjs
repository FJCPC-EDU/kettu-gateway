import fs from 'node:fs'
import path from 'node:path'

// Keep Magpie's one fetch round, but release the bridge stores for its I/O.
// Publication and learning use the same local gate as the editor's Save.
export function addProviderSaveOverlay(root, dir, overlay, models, replaceOnce) {
  const patch = (pkg, name, apply) => {
    const source = path.join(root, 'upstream', 'magpie', 'internal', pkg, name)
    const dest = path.join(dir, `${pkg}-${name}`)
    fs.writeFileSync(dest, apply(fs.readFileSync(source, 'utf8')))
    overlay.Replace[source] = dest
  }
  patch('gui', 'providers.go', gui => {
    const first = '\t\t\t\tif old == nil || old.Key != p.Key {\n'
    const next = '\t\t\t\t} else {\n\t\t\t\t\tif askHub {'
    const start = gui.indexOf(first)
    const end = gui.indexOf(next, start)
    if (start < 0 || end < 0) throw new Error('Pinned Save probe changed; review the overlay')
    const fetch = gui.slice(start + first.length, end).replace(/^\t/gm, '\t\t')
    gui = replaceOnce(gui, gui.slice(start, end), `\t\t\t\tcurrent := true
${first}\t\t\t\t\tcurrent = provider.KettuRunSaveProbe(r.Context(), ctx, *p, func(ctx context.Context) {
${fetch}\t\t\t\t\t})
`)
    gui = replaceOnce(gui, '\t\t\t\t\t\tp.FetchNewKeys(ctx, had)\n', `\t\t\t\t\t\tcurrent = provider.KettuRunSaveProbe(r.Context(), ctx, *p, func(ctx context.Context) {
\t\t\t\t\t\t\tp.FetchNewKeys(ctx, had)
\t\t\t\t\t\t})
`)
    gui = replaceOnce(gui, '\t"io"\n', '\t"io"\n\t"maps"\n')
    gui = replaceOnce(gui, '\t\t\t// a new key means a new vendor list is worth a try; keep it short\n', `\t\t\tvar outputs, compacts map[string]int
\t\t\tif req.Outputs != nil {
\t\t\t\toutputs = provider.OutputsOf(in.ID)
\t\t\t}
\t\t\tif req.Compacts != nil {
\t\t\t\tcompacts = provider.CompactsOf(in.ID)
\t\t\t}
\t\t\t// a new key means a new vendor list is worth a try; keep it short
`)
    gui = replaceOnce(gui, 'if req.Outputs != nil {\n\t\t\t\tif err := provider.SetModelOutputs(in.ID, req.Outputs);',
      'if req.Outputs != nil && maps.Equal(outputs, provider.OutputsOf(in.ID)) {\n\t\t\t\tif err := provider.SetModelOutputs(in.ID, req.Outputs);')
    gui = replaceOnce(gui, 'if req.Compacts != nil {\n\t\t\t\tif err := provider.SetModelCompacts(in.ID, req.Compacts);',
      'if req.Compacts != nil && maps.Equal(compacts, provider.CompactsOf(in.ID)) {\n\t\t\t\tif err := provider.SetModelCompacts(in.ID, req.Compacts);')
    return replaceOnce(gui, '\t\t\t\tcancel()\n\t\t\t\t// a Remote magpie just added', `\t\t\t\tcancel()
\t\t\t\tif !current {
\t\t\t\t\tif r.Context().Err() != nil {
\t\t\t\t\t\treturn
\t\t\t\t\t}
\t\t\t\t\t// A newer edit won; return its state, not the old probe's
\t\t\t\t\t// hints, and don't write the old post-fetch options.
\t\t\t\t\tplaced, unreached = "", nil
\t\t\t\t\tbreak
\t\t\t\t}
\t\t\t\t// a Remote magpie just added`)
  })

  // Model and capability cache writes are results of the probe, too. Do not
  // publish them if Save was canceled or the requested configuration changed.
  models = replaceOnce(models, 'context.WithTimeout(context.WithoutCancel(ctx), seekFor)', 'context.WithTimeout(kettuSeekContext(ctx), seekFor)')
  models = replaceOnce(models, '\t\tnoteSelf(p, ms)\n', `\t\terr = KettuCommitSaveProbe(ctx, func() error {
\t\t\tnoteSelf(p, ms)
\t\t\treturn nil
\t\t})
\t\tif err != nil {
\t\t\treturn nil, err
\t\t}
`)
  for (const [before, after] of [
    ['catalog.SaveLive(p.ID, base, ms)', 'kettuProbeLive(ctx, p.ID, base, ms)'],
    ['catalog.SaveLiveSides(p.ID, l.base, l.models, l.sides)', 'KettuCommitSaveProbe(ctx, func() error { return catalog.SaveLiveSides(p.ID, l.base, l.models, l.sides) })'],
    ['return p.setV1(base)', `next := base
\t_ = KettuCommitSaveProbe(ctx, func() error {
\t\tnext = p.setV1(base)
\t\treturn nil
\t})
\treturn next`],
    [`err := catalog.SaveLiveSides(p.ID, base, out, sides)
\tif err == nil {
\t\tp.giveOwnLists(own)
\t}`, `err := KettuCommitSaveProbe(ctx, func() error {
\t\tif err := catalog.SaveLiveSides(p.ID, base, out, sides); err != nil {
\t\t\treturn err
\t\t}
\t\tif p.giveOwnLists(own) > 0 {
\t\t\tkettuProbeSaved(ctx, p.ID)
\t\t}
\t\treturn nil
\t})`],
    ['last, err := kettuSeedAppliedList(p.ID, len(p.KeysOn()) > 1 || p.plansMixed())', `var last []string
\terr = KettuCommitSaveProbe(ctx, func() error {
\t\tlast, err = kettuSeedAppliedList(p.ID, len(p.KeysOn()) > 1 || p.plansMixed())
\t\treturn err
\t})`],
    [`taken, err = takeMatching(p.ID, func(q *Provider, id string) bool {
\t\t\treturn !slices.Contains(q.PickedFrom, id)
\t\t}, stampKept)`, `err = KettuCommitSaveProbe(ctx, func() error {
\t\t\ttaken, err = takeMatching(p.ID, func(q *Provider, id string) bool {
\t\t\t\treturn !slices.Contains(q.PickedFrom, id)
\t\t\t}, stampKept)
\t\t\treturn err
\t\t})`],
    ['dropped, taken, err = p.kettuApplyList(last, now, keyLists)', `err = KettuCommitSaveProbe(ctx, func() error {
\t\tdropped, taken, err = p.kettuApplyList(last, now, keyLists)
\t\treturn err
\t})`],
  ]) {
    // The Cline and Kilo list branches both publish in the same way.
    if (before === 'catalog.SaveLive(p.ID, base, ms)') {
      if (models.split(before).length !== 3) throw new Error('Pinned list publication changed; review the overlay')
      models = models.replaceAll(before, after)
    } else {
      models = replaceOnce(models, before, after)
    }
  }
  patch('provider', 'decide.go', source => {
    const before = 'catalog.SaveLive(decisionsID(p.ID), p.Decide, ms)'
    const after = 'kettuProbeLive(ctx, decisionsID(p.ID), p.Decide, ms)'
    const own = 'catalog.SaveLive(p.ID, p.Decide, ms)'
    if (source.split(before).length !== 6 || source.split(own).length !== 3) {
      throw new Error('Pinned decision list publication changed; review the overlay')
    }
    return source.replaceAll(before, after).replaceAll(own, 'kettuProbeLive(ctx, p.ID, p.Decide, ms)')
  })
  patch('provider', 'bedrock_new.go', source => replaceOnce(source,
    'if err := saveBedrock(p.ID, k); err != nil {',
    'if err := KettuCommitSaveProbe(ctx, func() error { return saveBedrock(p.ID, k) }); err != nil {'))
  patch('provider', 'remote_hub.go', source => replaceOnce(source,
    '\t\tfound(p.ID)\n', `\t\tif ctx.Value(kettuSaveProbeKey{}) != nil && KettuRemoteHubFound != nil {
\t\t\tKettuRemoteHubFound(ctx, p.ID)
\t\t} else {
\t\t\tfound(p.ID)
\t\t}
`) + '\nvar KettuRemoteHubFound func(context.Context, string)\n')
  patch('library', 'bridge_mcp.go', source => {
    if (!source.includes('\n\t"context"\n')) source = replaceOnce(source, 'import (\n', 'import (\n\t"context"\n')
    const begin = '\tprovider.RemoteHubFound = func(id string) {\n'
    const start = source.indexOf(begin)
    const end = source.indexOf('\n\t}\n}', start)
    if (start < 0 || end < 0) throw new Error('Pinned remote router adoption changed; review the overlay')
    return replaceOnce(source, source.slice(start, end + '\n\t}\n}'.length), `\tprovider.RemoteHubFound = func(id string) { kettuRemoteHubFound(context.Background(), id) }
\tprovider.KettuRemoteHubFound = kettuRemoteHubFound
}

func kettuRemoteHubFound(ctx context.Context, id string) {
\tvar changed bool
\tif err := provider.KettuCommitSaveProbe(ctx, func() error {
\t\tvar err error
\t\tchanged, err = adoptBridge(id)
\t\treturn err
\t}); err != nil {
\t\tlog.Printf("library: giving a Remote magpie's MCP router a server: %v", err)
\t} else if changed {
\t\tif _, err := Sync(); err != nil {
\t\t\tlog.Printf("library: syncing after a Remote magpie's MCP router: %v", err)
\t\t}
\t}
}`)
  })
  patch('provider', 'remote_moved.go', source => replaceOnce(source,
    '\t\tif ok, err := movedTo(id, p.Chat, u.Scheme+"://"+at); err != nil {', `\t\tvar ok bool
\t\terr := KettuCommitSaveProbe(ctx, func() error {
\t\t\tvar err error
\t\t\tok, err = movedTo(id, p.Chat, u.Scheme+"://"+at)
\t\t\treturn err
\t\t})
\t\tif err != nil {`))
  patch('provider', 'authheader.go', source => replaceOnce(source,
    'func(only string) { LearnAuthHeader(p.ID, only) }', `func(only string) {
\t\t_ = KettuCommitSaveProbe(ctx, func() error { LearnAuthHeader(p.ID, only); return nil })
\t}`))
  patch('provider', 'test.go', source => replaceOnce(source,
    '\t\tif err := Save(q.Provider); err != nil {', `\t\tif err := KettuCommitSaveProbe(ctx, func() error {
\t\t\tif err := Save(q.Provider); err != nil {
\t\t\t\treturn err
\t\t\t}
\t\t\tkettuProbeSaved(ctx, p.ID)
\t\t\treturn nil
\t\t}); err != nil {`))
  return models + `
// A Save is already committed before its vendor is asked. Only the same
// provider edit may publish probe results or complete the Save's tail.
type kettuSaveProbeKey struct{}

type kettuSaveProbe struct {
\tid, key string
\tedited time.Time
\tlocal func(func())
}

func (s *kettuSaveProbe) current() bool {
\tq, err := Find(s.id)
\treturn err == nil && q.ID == s.id && q.Key == s.key && q.Edited.Equal(s.edited)
}

func KettuRunSaveProbe(request, ctx context.Context, p Provider, probe func(context.Context)) bool {
\tgate, ok := request.(interface{ KettuProviderSaveProbe(func(func(func()))) })
\tif !ok {
\t\tprobe(ctx)
\t\treturn true
\t}
\ts := kettuSaveProbe{id: p.ID, key: p.Key, edited: p.Edited}
\tgate.KettuProviderSaveProbe(func(local func(func())) {
\t\ts.local = local
\t\tprobe(context.WithValue(ctx, kettuSaveProbeKey{}, &s))
\t})
\treturn request.Err() == nil && s.current()
}

func KettuCommitSaveProbe(ctx context.Context, commit func() error) error {
\ts, _ := ctx.Value(kettuSaveProbeKey{}).(*kettuSaveProbe)
\tif s == nil {
\t\treturn commit()
\t}
\tvar err error
\ts.local(func() {
\t\tif err = ctx.Err(); err != nil {
\t\t\treturn
\t\t}
\t\tif !s.current() {
\t\t\terr = errors.New("provider changed during the Save probe")
\t\t\treturn
\t\t}
\t\terr = commit()
\t})
\treturn err
}

// Region discovery and first-time key prefills can stamp their own local edit.
func kettuProbeSaved(ctx context.Context, id string) {
\tif s, _ := ctx.Value(kettuSaveProbeKey{}).(*kettuSaveProbe); s != nil {
\t\tif p, err := Find(id); err == nil {
\t\t\ts.edited = p.Edited
\t\t}
\t}
}

func kettuSeekContext(ctx context.Context) context.Context {
\tif ctx.Value(kettuSaveProbeKey{}) != nil {
\t\treturn ctx
\t}
\treturn context.WithoutCancel(ctx)
}

func kettuProbeLive(ctx context.Context, id, base string, ms []catalog.Model) error {
\treturn KettuCommitSaveProbe(ctx, func() error { return catalog.SaveLive(id, base, ms) })
}
`
}

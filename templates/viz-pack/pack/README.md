# __PACK__

A Nebula visualization pack. Every type in `nebula.json` under `contributes.visualizations` has a folder in `src/<type>/`
and sample frames in `fixtures/<type>/`. Authoring guide: `docs/EXTENSIONS-VIZ.md` in the Nebula repository.

```
npm install
npm run build        # bundles web/index.js, merges the schemas into nebula.json, enforces the size budget
npm test             # conformViz for every type (mount, resize, data shapes, a11y, export, events, cleanup, network, 200k rows, size)
npm run pack         # dist/__PACK__.nebulaext (sign with: nebula ext pack . --key your.key)
```

Add a type: copy a folder `src/<type>/` and `fixtures/<ns>.viz.<type>/`, add an entry to `contributes.visualizations` in
`nebula.json` (id `<ns>.viz.<type>`, accepts, capabilities, interactions; the schemas and preview are merged by `npm run build`)
and import and register it in `src/index.ts`. The tests pick the new type up on their own.

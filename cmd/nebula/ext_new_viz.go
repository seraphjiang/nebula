package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	vizpack "nebula.dev/nebula/templates/viz-pack"
)

// `nebula ext new <dir> --kind viz --id <pack-id> [--types a,b] [--name title]` writes a visualization pack repository
// (ADR 0002 section 12): manifest, one folder per type with schemas, preview and a working starter implementation,
// fixtures, a build script that enforces the size budget, conformance tests and a CI workflow. The files come from
// templates/viz-pack (embedded); only nebula.json and src/index.ts are generated, because they list the types.
// It never overwrites: the target directory must be missing or empty.

var (
	vizPackID = regexp.MustCompile(`^[a-z0-9]+(\.[a-z0-9-]+)+$`)
	vizTypeID = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*$`)
)

func extNew(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("ext new", flag.ContinueOnError)
	kind := fs.String("kind", "", "kind of extension to scaffold: viz (default: the worked example of docs/EXTENSION-GUIDE.md)")
	publisher := fs.String("publisher", "acme", "publisher namespace of a new extension: its id is <publisher>.<name> (change it to yours)")
	outDir := fs.String("out", "", "directory to write a new extension to (default ./<name>)")
	id := fs.String("id", "", "pack id, dotted lower case (for example acme.viz-flow)")
	types := fs.String("types", "bars", "comma separated short names of the visualization types")
	name := fs.String("name", "", "human name of the pack (default from the id)")
	var pos []string
	for len(args) > 0 {
		if err := fs.Parse(args); err != nil {
			return err
		}
		args = fs.Args()
		if len(args) > 0 {
			pos, args = append(pos, args[0]), args[1:]
		}
	}
	if len(pos) != 1 {
		return usageErr("usage: nebula ext new <name> [--publisher acme] [--out dir]   |   nebula ext new <dir> --kind viz --id <pack-id> [--types a,b] [--name title]")
	}
	if *kind == "" || *kind == "ui" {
		return extNewUI(pos[0], *publisher, *outDir, out)
	}
	if *kind != "viz" {
		return fmt.Errorf("--kind must be viz (the only kind with a scaffold so far), got %q", *kind)
	}
	var list []string
	for _, t := range strings.Split(*types, ",") {
		if t = strings.TrimSpace(t); t != "" {
			list = append(list, t)
		}
	}
	files, err := vizScaffold(*id, *name, list)
	if err != nil {
		return err
	}
	dir := pos[0]
	if ents, err := os.ReadDir(dir); err == nil && len(ents) > 0 {
		return fmt.Errorf("%s exists and is not empty; the scaffold never overwrites", dir)
	}
	names := make([]string, 0, len(files))
	for p, b := range files {
		dst := filepath.Join(dir, filepath.FromSlash(p))
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(dst, b, 0o644); err != nil {
			return err
		}
		names = append(names, p)
	}
	fmt.Fprintf(out, "created visualization pack %s in %s (%d files)\nnext: cd %s && npm install && npm run build && npm test\nguide: docs/EXTENSIONS-VIZ.md\n", *id, dir, len(names), dir)
	return nil
}

// vizScaffold returns relative path -> content for a pack. Pure, so tests need no disk.
func vizScaffold(packID, name string, types []string) (map[string][]byte, error) {
	if !vizPackID.MatchString(packID) || len(packID) > 80 {
		return nil, fmt.Errorf("--id %q must look like acme.viz-flow (lower case, dotted)", packID)
	}
	if len(types) == 0 || len(types) > 32 {
		return nil, fmt.Errorf("--types needs between 1 and 32 names")
	}
	ns := packID[:strings.Index(packID, ".")]
	seen := map[string]bool{}
	for _, t := range types {
		if !vizTypeID.MatchString(t) || len(t) > 40 {
			return nil, fmt.Errorf("type name %q must be lower case words joined by hyphens (for example state-timeline)", t)
		}
		if seen[t] {
			return nil, fmt.Errorf("type %q is listed twice", t)
		}
		seen[t] = true
	}
	if name == "" {
		name = vizTitle(strings.TrimPrefix(packID[strings.LastIndex(packID, ".")+1:], "viz-")) + " visualizations"
	}
	files := map[string][]byte{}
	pk := strings.NewReplacer("__PACK__", packID, "__NS__", ns)
	// pack/ once
	err := fs.WalkDir(vizpack.FS, "pack", func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := vizpack.FS.ReadFile(p)
		if err != nil {
			return err
		}
		files[strings.TrimPrefix(p, "pack/")] = []byte(pk.Replace(string(b)))
		return nil
	})
	if err != nil {
		return nil, err
	}
	// type/ per type
	type decl struct {
		ID          string         `json:"id"`
		Version     string         `json:"version"`
		Title       string         `json:"title"`
		Description string         `json:"description"`
		Icon        string         `json:"icon"`
		Category    string         `json:"category"`
		Engines     map[string]any `json:"engines"`
		Accepts     []any          `json:"accepts"`
		Options     any            `json:"optionsSchema"`
		Editor      any            `json:"editorSchema"`
		Caps        []string       `json:"capabilities"`
		Inter       []string       `json:"interactions"`
		Preview     string         `json:"preview"`
		Size        map[string]int `json:"sizeHint"`
	}
	var decls []decl
	var imports, regs strings.Builder
	for i, t := range types {
		id := ns + ".viz." + t
		title := vizTitle(t)
		r := strings.NewReplacer("__PACK__", packID, "__NS__", ns, "__TYPE__", t, "__TYPE_ID__", id, "__TITLE__", title)
		err := fs.WalkDir(vizpack.FS, "type", func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			b, err := vizpack.FS.ReadFile(p)
			if err != nil {
				return err
			}
			files[r.Replace(strings.TrimPrefix(p, "type/"))] = []byte(r.Replace(string(b)))
			return nil
		})
		if err != nil {
			return nil, err
		}
		var opt, ed any
		if err := json.Unmarshal(files[path.Join("src", t, "options.schema.json")], &opt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(files[path.Join("src", t, "editor.schema.json")], &ed); err != nil {
			return nil, err
		}
		decls = append(decls, decl{
			ID: id, Version: "0.1.0", Title: title, Description: "Describe what " + title + " shows.", Icon: "chart-bar", Category: "basic",
			Engines: map[string]any{"viz": "^1.0.0"},
			Accepts: []any{map[string]any{"shape": "table", "min": map[string]int{"string": 1, "number": 1}, "max": map[string]int{"frames": 1}}},
			Options: opt, Editor: ed, Caps: []string{"export-csv"}, Inter: []string{"filter"},
			Preview: "web/" + t + ".preview.png", Size: map[string]int{"minW": 3, "minH": 3, "defaultW": 6, "defaultH": 4},
		})
		fmt.Fprintf(&imports, "import t%d from \"./%s/index\";\n", i, t)
		fmt.Fprintf(&regs, "    ctx.viz.register(%q, t%d);\n", id, i)
	}
	man := map[string]any{
		"id": packID, "name": name, "version": "0.1.0", "categories": []string{"visualization"},
		"engines": map[string]string{"nebula": "^0.1.0", "sdk": "^0.1.0", "viz": "^1.0.0"},
		"web":     map[string]any{"entry": "web/index.js", "isolation": "shadow"},
		// a visualization pack receives frames from the host: viz:render is mandatory (the server refuses the manifest without it) and it needs no data or network permission (ADR 0002 section 10)
		"permissions": []string{"viz:render"},
		"contributes": map[string]any{"visualizations": decls},
	}
	b, err := json.MarshalIndent(man, "", "  ")
	if err != nil {
		return nil, err
	}
	files["nebula.json"] = append(b, '\n')
	files["src/index.ts"] = []byte("// Registers every visualization type of the pack. Generated by `nebula ext new`; add a line per new type.\nimport { defineExtension } from \"@nebula/sdk\";\n" +
		imports.String() + "\nexport default defineExtension({\n  activate(ctx) {\n    if (!ctx.viz) { ctx.log.warn(\"this Nebula has no visualization host (ctx.viz); the pack stays inactive\"); return; }\n" +
		regs.String() + "  },\n});\n")
	return files, nil
}

func vizTitle(s string) string {
	s = strings.ReplaceAll(s, "-", " ")
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

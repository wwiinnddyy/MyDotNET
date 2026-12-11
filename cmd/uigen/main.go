package main

import (
	"bytes"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode"
)

type EnumType struct {
	Name       string
	GoBaseType string // uint8, uint16, int, int32
	CSBaseType string // byte, ushort, int
	Values     []EnumValue
}

type EnumValue struct {
	Name string
}

type ParamInfo struct {
	Name       string
	GoType     string
	Kind       string // scalar, enum, color, ptr_string, ptr_bool, ptr_float32, ptr_int, string_slice, children_fn
	EnumName   string
	ElemGoType string
}

type WidgetInfo struct {
	Op          uint16
	Name        string
	Params      []ParamInfo
	HasChildren bool
	BindKind    string // "", "string", "bool", "float32", "int"
	IsContainer bool   // Column/Row/Box/etc. (either has fn func() or is known container)
}

type ModifierInfo struct {
	Op     uint16
	Name   string
	Params []ParamInfo
}

var knownContainerWidgets = map[string]bool{
	"Column": true, "Row": true, "Box": true, "Card": true, "Scroll": true,
	"Stack": true, "Grid": true, "Wrap": true, "Center": true, "ScrollArea": true,
	"Panel": true, "Group": true, "Toolbar": true, "Sidebar": true, "Header": true,
	"Footer": true, "Popover": true, "Tooltip": true, "ButtonBase": true,
}

var skipModifiers = map[string]bool{
	// Handled explicitly in core ViewNode / event layer or non-modifier helpers
	"Children": true, "Child": true, "Key": true, "OnClick": true, "OnChange": true,
	"OnSubmit": true, "OnShortcut": true, "Clicked": true, "Hovered": true, "Focused": true,
	"Pressed": true, "Changed": true, "Submitted": true, "ScrollTo": true, "Focus": true,
	"Blur": true, "Bounds": true, "ID": true, "Tooltip": true,
}

var skipWidgets = map[string]bool{
	// Special or non-standard widgets handled separately
	"View": true, "WebView": true, "Textf": true,
}

func main() {
	mygoUIDir := flag.String("mygo-ui", filepath.Join("..", "mygo", "ui"), "path to mygo/ui package directory")
	csOut := flag.String("cs-out", filepath.Join("dotnet", "src", "MyDotNET.UI", "Generated", "UiGenerated.g.cs"), "output path for C# generated UI SDK")
	goOut := flag.String("go-out", filepath.Join("internal", "uibridge", "replay_gen.go"), "output path for Go generated command replayer")
	flag.Parse()

	fset := token.NewFileSet()
	entries, err := os.ReadDir(*mygoUIDir)
	if err != nil {
		fatalf("read dir %s: %v", *mygoUIDir, err)
	}

	var files []*ast.File
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(*mygoUIDir, name), nil, 0)
		if err != nil {
			continue
		}
		files = append(files, f)
	}

	// Pass 1: collect exported integer enum types
	enums := collectEnums(files)

	// Pass 2: collect widgets & modifiers from api_gen.go (and other exported files)
	var widgets []WidgetInfo
	var modifiers []ModifierInfo
	seenWidgets := map[string]bool{}
	seenModifiers := map[string]bool{}
	totalWidgets, skippedWidgets := 0, 0
	totalMods, skippedMods := 0, 0

	for _, f := range files {
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Name == nil || !ast.IsExported(fn.Name.Name) {
				continue
			}

			// Element modifier method: func (_handle Element) Name(...) Element
			if fn.Recv != nil && len(fn.Recv.List) == 1 {
				recvType := exprToString(fn.Recv.List[0].Type)
				if recvType != "Element" {
					continue
				}
				name := fn.Name.Name
				if seenModifiers[name] {
					continue
				}
				seenModifiers[name] = true
				totalMods++
				if skipModifiers[name] || !returnsSingle(fn.Type.Results, "Element") {
					skippedMods++
					continue
				}
				params, ok := parseModifierParams(fn.Type.Params, enums)
				if !ok {
					skippedMods++
					continue
				}
				modifiers = append(modifiers, ModifierInfo{Name: name, Params: params})
				continue
			}

			// Top-level widget function: func Name(c *Context, ...) Element
			if fn.Recv == nil && fn.Type.Params != nil && len(fn.Type.Params.List) >= 1 {
				firstType := exprToString(fn.Type.Params.List[0].Type)
				if firstType != "*Context" {
					continue
				}
				name := fn.Name.Name
				if seenWidgets[name] {
					continue
				}
				seenWidgets[name] = true
				totalWidgets++
				if skipWidgets[name] || !returnsSingle(fn.Type.Results, "Element") {
					skippedWidgets++
					continue
				}
				w, ok := parseWidget(name, fn.Type.Params, enums)
				if !ok {
					skippedWidgets++
					continue
				}
				widgets = append(widgets, w)
			}
		}
	}

	sort.Slice(widgets, func(i, j int) bool { return widgets[i].Name < widgets[j].Name })
	sort.Slice(modifiers, func(i, j int) bool { return modifiers[i].Name < modifiers[j].Name })

	for i := range widgets {
		widgets[i].Op = uint16(i + 1)
	}
	for i := range modifiers {
		modifiers[i].Op = uint16(i + 1)
	}

	// Collect actually referenced enums so generated C# stays clean and compiles with zero unused noise
	usedEnums := map[string]bool{}
	for _, w := range widgets {
		for _, p := range w.Params {
			if p.Kind == "enum" {
				usedEnums[p.EnumName] = true
			}
		}
	}
	for _, m := range modifiers {
		for _, p := range m.Params {
			if p.Kind == "enum" {
				usedEnums[p.EnumName] = true
			}
		}
	}

	if err := os.MkdirAll(filepath.Dir(*csOut), 0o755); err != nil {
		fatalf("mkdir cs-out: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(*goOut), 0o755); err != nil {
		fatalf("mkdir go-out: %v", err)
	}

	if err := os.WriteFile(*csOut, generateCSharp(widgets, modifiers, enums, usedEnums), 0o644); err != nil {
		fatalf("write cs-out: %v", err)
	}
	if err := os.WriteFile(*goOut, generateGo(widgets, modifiers, enums), 0o644); err != nil {
		fatalf("write go-out: %v", err)
	}

	fmt.Printf("uigen complete:\n")
	fmt.Printf("  Widgets:   %d generated / %d total (%d skipped)\n", len(widgets), totalWidgets, skippedWidgets)
	fmt.Printf("  Modifiers: %d generated / %d total (%d skipped)\n", len(modifiers), totalMods, skippedMods)
	fmt.Printf("  Enums:     %d referenced\n", len(usedEnums))
	fmt.Printf("  C# output: %s\n", *csOut)
	fmt.Printf("  Go output: %s\n", *goOut)
}

func collectEnums(files []*ast.File) map[string]*EnumType {
	enums := map[string]*EnumType{}
	for _, f := range files {
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.TYPE {
				continue
			}
			for _, spec := range gd.Specs {
				ts, ok := spec.(*ast.TypeSpec)
				if !ok || !ast.IsExported(ts.Name.Name) {
					continue
				}
				base := exprToString(ts.Type)
				var csBase string
				switch base {
				case "uint8", "byte":
					csBase = "byte"
				case "uint16":
					csBase = "ushort"
				case "int", "int32":
					csBase = "int"
				case "uint32":
					csBase = "uint"
				default:
					continue
				}
				enums[ts.Name.Name] = &EnumType{
					Name:       ts.Name.Name,
					GoBaseType: base,
					CSBaseType: csBase,
				}
			}
		}
	}

	// Collect exported const values for each enum
	for _, f := range files {
		for _, decl := range f.Decls {
			gd, ok := decl.(*ast.GenDecl)
			if !ok || gd.Tok != token.CONST {
				continue
			}
			var lastType string
			for _, spec := range gd.Specs {
				vs, ok := spec.(*ast.ValueSpec)
				if !ok {
					continue
				}
				if vs.Type != nil {
					lastType = exprToString(vs.Type)
				}
				if lastType == "" {
					continue
				}
				et, exists := enums[lastType]
				if !exists {
					continue
				}
				for _, ident := range vs.Names {
					if ast.IsExported(ident.Name) {
						et.Values = append(et.Values, EnumValue{Name: ident.Name})
					}
				}
			}
		}
	}
	return enums
}

func returnsSingle(results *ast.FieldList, want string) bool {
	if results == nil || len(results.List) != 1 {
		return false
	}
	if len(results.List[0].Names) > 1 {
		return false
	}
	return exprToString(results.List[0].Type) == want
}

func parseModifierParams(fl *ast.FieldList, enums map[string]*EnumType) ([]ParamInfo, bool) {
	if fl == nil {
		return nil, true
	}
	var out []ParamInfo
	idx := 0
	for _, field := range fl.List {
		t := exprToString(field.Type)
		names := fieldNames(field, &idx)
		for _, n := range names {
			p, ok := classifyScalarParam(n, t, enums)
			if !ok {
				return nil, false
			}
			out = append(out, p)
		}
	}
	return out, true
}

func parseWidget(name string, fl *ast.FieldList, enums map[string]*EnumType) (WidgetInfo, bool) {
	w := WidgetInfo{Name: name}
	idx := 0
	// Flatten all params after the first (*Context)
	type rawP struct {
		name string
		typ  string
	}
	var raw []rawP
	for fi, field := range fl.List {
		t := exprToString(field.Type)
		if fi == 0 {
			// Skip the first parameter (c *Context); if grouped like (c, d *Context), handle cleanly
			if len(field.Names) <= 1 {
				continue
			}
			for _, ident := range field.Names[1:] {
				raw = append(raw, rawP{name: ident.Name, typ: t})
			}
			continue
		}
		for _, n := range fieldNames(field, &idx) {
			raw = append(raw, rawP{name: n, typ: t})
		}
	}

	bindCount := 0
	for i, rp := range raw {
		if rp.typ == "func()" && i == len(raw)-1 {
			w.HasChildren = true
			w.IsContainer = true
			w.Params = append(w.Params, ParamInfo{Name: rp.name, GoType: rp.typ, Kind: "children_fn"})
			continue
		}
		switch rp.typ {
		case "*string":
			bindCount++
			if bindCount > 1 {
				return WidgetInfo{}, false
			}
			w.BindKind = "string"
			w.Params = append(w.Params, ParamInfo{Name: rp.name, GoType: rp.typ, Kind: "ptr_string"})
			continue
		case "*bool":
			bindCount++
			if bindCount > 1 {
				return WidgetInfo{}, false
			}
			w.BindKind = "bool"
			w.Params = append(w.Params, ParamInfo{Name: rp.name, GoType: rp.typ, Kind: "ptr_bool"})
			continue
		case "*float32":
			bindCount++
			if bindCount > 1 {
				return WidgetInfo{}, false
			}
			w.BindKind = "float32"
			w.Params = append(w.Params, ParamInfo{Name: rp.name, GoType: rp.typ, Kind: "ptr_float32"})
			continue
		case "*int":
			bindCount++
			if bindCount > 1 {
				return WidgetInfo{}, false
			}
			w.BindKind = "int"
			w.Params = append(w.Params, ParamInfo{Name: rp.name, GoType: rp.typ, Kind: "ptr_int"})
			continue
		case "[]string":
			w.Params = append(w.Params, ParamInfo{Name: rp.name, GoType: rp.typ, Kind: "string_slice"})
			continue
		}
		p, ok := classifyScalarParam(rp.name, rp.typ, enums)
		if !ok {
			return WidgetInfo{}, false
		}
		w.Params = append(w.Params, p)
	}

	if knownContainerWidgets[name] {
		w.IsContainer = true
	}
	return w, true
}

func classifyScalarParam(name, typ string, enums map[string]*EnumType) (ParamInfo, bool) {
	switch typ {
	case "bool", "int", "int32", "uint8", "uint16", "uint32", "float32", "float64", "string":
		return ParamInfo{Name: name, GoType: typ, Kind: "scalar"}, true
	case "Color":
		return ParamInfo{Name: name, GoType: typ, Kind: "color"}, true
	}
	if _, ok := enums[typ]; ok {
		return ParamInfo{Name: name, GoType: typ, Kind: "enum", EnumName: typ}, true
	}
	return ParamInfo{}, false
}

func fieldNames(f *ast.Field, idx *int) []string {
	if len(f.Names) == 0 {
		*idx++
		return []string{fmt.Sprintf("arg%d", *idx)}
	}
	out := make([]string, len(f.Names))
	for i, id := range f.Names {
		out[i] = id.Name
	}
	return out
}

func exprToString(e ast.Expr) string {
	switch x := e.(type) {
	case *ast.Ident:
		return x.Name
	case *ast.StarExpr:
		return "*" + exprToString(x.X)
	case *ast.ArrayType:
		if x.Len == nil {
			return "[]" + exprToString(x.Elt)
		}
		return "[N]" + exprToString(x.Elt)
	case *ast.SelectorExpr:
		return exprToString(x.X) + "." + x.Sel.Name
	case *ast.FuncType:
		if (x.Params == nil || len(x.Params.List) == 0) && (x.Results == nil || len(x.Results.List) == 0) {
			return "func()"
		}
		return "func(...)"
	case *ast.Ellipsis:
		return "..." + exprToString(x.Elt)
	default:
		return "unsupported"
	}
}

func csTypeForParam(p ParamInfo, enums map[string]*EnumType) string {
	switch p.Kind {
	case "color":
		return "UiColor"
	case "enum":
		return "Ui" + p.EnumName
	case "ptr_string":
		return "string"
	case "ptr_bool":
		return "bool"
	case "ptr_float32":
		return "float"
	case "ptr_int":
		return "int"
	case "string_slice":
		return "IReadOnlyList<string>"
	case "scalar":
		switch p.GoType {
		case "bool":
			return "bool"
		case "int", "int32":
			return "int"
		case "uint8":
			return "byte"
		case "uint16":
			return "ushort"
		case "uint32":
			return "uint"
		case "float32":
			return "float"
		case "float64":
			return "double"
		case "string":
			return "string"
		}
	}
	return "object"
}

func safeCSIdent(name string) string {
	switch name {
	case "string", "bool", "int", "float", "double", "checked", "object", "base", "event", "in", "out", "ref", "params", "lock", "default", "class", "struct", "readonly", "value", "key", "operator", "switch", "case":
		return "@" + name
	}
	return name
}

func exportCSName(name string) string {
	if name == "" {
		return "Arg"
	}
	r := []rune(name)
	r[0] = unicode.ToUpper(r[0])
	return string(r)
}

func generateCSharp(widgets []WidgetInfo, modifiers []ModifierInfo, enums map[string]*EnumType, usedEnums map[string]bool) []byte {
	var b bytes.Buffer
	b.WriteString("// <auto-generated by cmd/uigen from mygo/ui/>\n")
	b.WriteString("#nullable enable\n")
	b.WriteString("using System;\n")
	b.WriteString("using System.Collections.Generic;\n")
	b.WriteString("using MyDotNET.Core;\n\n")
	b.WriteString("namespace MyDotNET.UI;\n\n")

	// Enums
	enumNames := make([]string, 0, len(usedEnums))
	for n := range usedEnums {
		enumNames = append(enumNames, n)
	}
	sort.Strings(enumNames)
	for _, n := range enumNames {
		et := enums[n]
		fmt.Fprintf(&b, "public enum Ui%s : %s\n{\n", et.Name, et.CSBaseType)
		if len(et.Values) == 0 {
			b.WriteString("    Default = 0,\n")
		} else {
			for i, v := range et.Values {
				fmt.Fprintf(&b, "    %s = %d,\n", v.Name, i)
			}
		}
		b.WriteString("}\n\n")
	}

	// Widget Opcode constants
	b.WriteString("public static class GeneratedWidgetOp\n{\n")
	for _, w := range widgets {
		fmt.Fprintf(&b, "    public const ushort %s = %d;\n", w.Name, w.Op)
	}
	b.WriteString("    public const ushort GoSlot = 0xFFFE;\n")
	b.WriteString("    public const ushort EndChildren = 0xFFFF;\n")
	b.WriteString("}\n\n")

	// Modifier Opcode constants
	b.WriteString("public static class GeneratedModOp\n{\n")
	for _, m := range modifiers {
		fmt.Fprintf(&b, "    public const ushort %s = %d;\n", m.Name, m.Op)
	}
	b.WriteString("}\n\n")

	// Modifier extension methods on ViewNode
	b.WriteString("public static class GeneratedModifiers\n{\n")
	for _, m := range modifiers {
		var sigParts []string
		for _, p := range m.Params {
			sigParts = append(sigParts, fmt.Sprintf("%s %s", csTypeForParam(p, enums), safeCSIdent(p.Name)))
		}
		sig := ""
		if len(sigParts) > 0 {
			sig = ", " + strings.Join(sigParts, ", ")
		}
		fmt.Fprintf(&b, "    public static T %s<T>(this T node%s) where T : ViewNode\n    {\n", m.Name, sig)
		fmt.Fprintf(&b, "        node.AddModifier(GeneratedModOp.%s, buf => {\n", m.Name)
		for _, p := range m.Params {
			writeCSEncode(&b, "            ", p, safeCSIdent(p.Name), enums)
		}
		b.WriteString("        });\n")
		b.WriteString("        return node;\n    }\n")
	}
	b.WriteString("}\n\n")

	// Widget classes
	for _, w := range widgets {
		baseClass := "ViewNode"
		if w.IsContainer {
			baseClass = "ContainerNode"
		}
		// Build constructor parameters (non-children params + optional key)
		var ctorParams []string
		var fields []ParamInfo
		for _, p := range w.Params {
			if p.Kind == "children_fn" {
				continue
			}
			fields = append(fields, p)
			ctorParams = append(ctorParams, fmt.Sprintf("%s %s", csTypeForParam(p, enums), safeCSIdent(p.Name)))
		}
		ctorParams = append(ctorParams, "string? key = null")

		fmt.Fprintf(&b, "public sealed class %s : %s\n{\n", w.Name, baseClass)
		for _, p := range fields {
			fmt.Fprintf(&b, "    private readonly %s _%s;\n", csTypeForParam(p, enums), p.Name)
		}
		fmt.Fprintf(&b, "    public override ushort Opcode => GeneratedWidgetOp.%s;\n", w.Name)
		fmt.Fprintf(&b, "    internal override bool HasChildrenFlag => %v;\n", w.IsContainer)

		fmt.Fprintf(&b, "    public %s(%s)\n    {\n", w.Name, strings.Join(ctorParams, ", "))
		for _, p := range fields {
			fmt.Fprintf(&b, "        _%s = %s;\n", p.Name, safeCSIdent(p.Name))
		}
		b.WriteString("        if (!string.IsNullOrEmpty(key)) this.Key(key);\n")
		b.WriteString("    }\n")

		// Typed OnChange helper for bound form widgets
		switch w.BindKind {
		case "string":
			fmt.Fprintf(&b, "    public %s OnChange(Action<string> handler) { OnStringChangeHandler = handler; return this; }\n", w.Name)
		case "bool":
			fmt.Fprintf(&b, "    public %s OnChange(Action<bool> handler) { OnBoolChangeHandler = handler; return this; }\n", w.Name)
		case "float32":
			fmt.Fprintf(&b, "    public %s OnChange(Action<float> handler) { OnFloatChangeHandler = handler; return this; }\n", w.Name)
		case "int":
			fmt.Fprintf(&b, "    public %s OnChange(Action<int> handler) { OnIntChangeHandler = handler; return this; }\n", w.Name)
		}

		b.WriteString("    internal override void EncodePayload(NativeBuffer buf)\n    {\n")
		for _, p := range fields {
			writeCSEncode(&b, "        ", p, "_"+p.Name, enums)
		}
		b.WriteString("    }\n")
		b.WriteString("}\n\n")
	}

	return b.Bytes()
}

func writeCSEncode(b *bytes.Buffer, indent string, p ParamInfo, expr string, enums map[string]*EnumType) {
	switch p.Kind {
	case "color":
		fmt.Fprintf(b, "%sbuf.WriteUInt32(%s.Pack());\n", indent, expr)
	case "enum":
		fmt.Fprintf(b, "%sbuf.WriteInt32((int)%s);\n", indent, expr)
	case "ptr_string":
		fmt.Fprintf(b, "%sbuf.WriteString(%s);\n", indent, expr)
	case "ptr_bool":
		fmt.Fprintf(b, "%sbuf.WriteByte(%s ? (byte)1 : (byte)0);\n", indent, expr)
	case "ptr_float32":
		fmt.Fprintf(b, "%sbuf.WriteSingle(%s);\n", indent, expr)
	case "ptr_int":
		fmt.Fprintf(b, "%sbuf.WriteInt32(%s);\n", indent, expr)
	case "string_slice":
		fmt.Fprintf(b, "%sbuf.WriteInt32(%s.Count);\n", indent, expr)
		fmt.Fprintf(b, "%sfor (int _i = 0; _i < %s.Count; _i++) buf.WriteString(%s[_i]);\n", indent, expr, expr)
	case "scalar":
		switch p.GoType {
		case "bool":
			fmt.Fprintf(b, "%sbuf.WriteByte(%s ? (byte)1 : (byte)0);\n", indent, expr)
		case "int", "int32":
			fmt.Fprintf(b, "%sbuf.WriteInt32(%s);\n", indent, expr)
		case "uint8":
			fmt.Fprintf(b, "%sbuf.WriteByte(%s);\n", indent, expr)
		case "uint16":
			fmt.Fprintf(b, "%sbuf.WriteInt32(%s);\n", indent, expr)
		case "uint32":
			fmt.Fprintf(b, "%sbuf.WriteUInt32(%s);\n", indent, expr)
		case "float32":
			fmt.Fprintf(b, "%sbuf.WriteSingle(%s);\n", indent, expr)
		case "float64":
			fmt.Fprintf(b, "%sbuf.WriteSingle((float)%s);\n", indent, expr)
		case "string":
			fmt.Fprintf(b, "%sbuf.WriteString(%s);\n", indent, expr)
		}
	}
}

func generateGo(widgets []WidgetInfo, modifiers []ModifierInfo, enums map[string]*EnumType) []byte {
	var b bytes.Buffer
	b.WriteString("// Code generated by cmd/uigen from mygo/ui. DO NOT EDIT.\n\n")
	b.WriteString("package uibridge\n\n")
	b.WriteString("import \"github.com/egoist/mygo/ui\"\n\n")

	b.WriteString("const (\n")
	b.WriteString("\topGoSlot      uint16 = 0xFFFE\n")
	b.WriteString("\topEndChildren uint16 = 0xFFFF\n")
	b.WriteString(")\n\n")

	// applyGeneratedModifier
	b.WriteString("func applyGeneratedModifier(el ui.Element, modOp uint16, r *cmdReader) ui.Element {\n")
	b.WriteString("\tswitch modOp {\n")
	for _, m := range modifiers {
		fmt.Fprintf(&b, "\tcase %d: // %s\n", m.Op, m.Name)
		var args []string
		for i, p := range m.Params {
			v := fmt.Sprintf("a%d", i)
			writeGoDecode(&b, "\t\t", v, p, enums)
			args = append(args, v)
		}
		fmt.Fprintf(&b, "\t\treturn el.%s(%s)\n", m.Name, strings.Join(args, ", "))
	}
	b.WriteString("\tdefault:\n\t\treturn el\n\t}\n}\n\n")

	// replayGeneratedWidget
	b.WriteString("func (b *Bridge) replayGeneratedWidget(op uint16, c, nodeCtx *ui.Context, stateKey string, changeKind byte, changeHandlerID uint32, hasChange bool, r *cmdReader, applyMods func(ui.Element) ui.Element, events *[]byte) (ui.Element, bool) {\n")
	b.WriteString("\tswitch op {\n")
	for _, w := range widgets {
		fmt.Fprintf(&b, "\tcase %d: // %s\n", w.Op, w.Name)
		var callArgs []string
		callArgs = append(callArgs, "nodeCtx")
		var bindVar string
		var bindPrev string

		for i, p := range w.Params {
			v := fmt.Sprintf("p%d", i)
			switch p.Kind {
			case "children_fn":
				callArgs = append(callArgs, "func() { b.replayChildren(c, r, events) }")
			case "ptr_string":
				fmt.Fprintf(&b, "\t\tcsVal := r.readString()\n")
				fmt.Fprintf(&b, "\t\tst := b.syncTextState(stateKey, csVal)\n")
				fmt.Fprintf(&b, "\t\tprevVal := st.val\n")
				callArgs = append(callArgs, "&st.val")
				bindVar = "st"
				bindPrev = "prevVal"
			case "ptr_bool":
				fmt.Fprintf(&b, "\t\tcsVal := r.readByte() != 0\n")
				fmt.Fprintf(&b, "\t\tst := b.syncBoolState(stateKey, csVal)\n")
				fmt.Fprintf(&b, "\t\tprevVal := st.val\n")
				callArgs = append(callArgs, "&st.val")
				bindVar = "st"
				bindPrev = "prevVal"
			case "ptr_float32":
				fmt.Fprintf(&b, "\t\tcsVal := r.readF32()\n")
				fmt.Fprintf(&b, "\t\tst := b.syncFloatState(stateKey, csVal)\n")
				fmt.Fprintf(&b, "\t\tprevVal := st.val\n")
				callArgs = append(callArgs, "&st.val")
				bindVar = "st"
				bindPrev = "prevVal"
			case "ptr_int":
				fmt.Fprintf(&b, "\t\tcsVal := int(r.readI32())\n")
				fmt.Fprintf(&b, "\t\tst := b.syncIntState(stateKey, csVal)\n")
				fmt.Fprintf(&b, "\t\tprevVal := st.val\n")
				callArgs = append(callArgs, "&st.val")
				bindVar = "st"
				bindPrev = "prevVal"
			default:
				writeGoDecode(&b, "\t\t", v, p, enums)
				callArgs = append(callArgs, v)
			}
		}

		fmt.Fprintf(&b, "\t\tel := applyMods(ui.%s(%s))\n", w.Name, strings.Join(callArgs, ", "))

		// Emit change event if Go-hosted state mutated
		if bindVar != "" {
			switch w.BindKind {
			case "string":
				fmt.Fprintf(&b, "\t\tif %s.val != %s {\n\t\t\t%s.lastCS = %s.val\n\t\t\tif hasChange && changeKind == eventChangeString {\n\t\t\t\tappendStringEvent(events, changeHandlerID, %s.val)\n\t\t\t}\n\t\t}\n", bindVar, bindPrev, bindVar, bindVar, bindVar)
			case "bool":
				fmt.Fprintf(&b, "\t\tif %s.val != %s {\n\t\t\t%s.lastCS = %s.val\n\t\t\tif hasChange && changeKind == eventChangeBool {\n\t\t\t\tappendBoolEvent(events, changeHandlerID, %s.val)\n\t\t\t}\n\t\t}\n", bindVar, bindPrev, bindVar, bindVar, bindVar)
			case "float32":
				fmt.Fprintf(&b, "\t\tif %s.val != %s {\n\t\t\t%s.lastCS = %s.val\n\t\t\tif hasChange && changeKind == eventChangeFloat {\n\t\t\t\tappendFloatEvent(events, changeHandlerID, %s.val)\n\t\t\t}\n\t\t}\n", bindVar, bindPrev, bindVar, bindVar, bindVar)
			case "int":
				fmt.Fprintf(&b, "\t\tif %s.val != %s {\n\t\t\t%s.lastCS = %s.val\n\t\t\tif hasChange && changeKind == eventChangeInt {\n\t\t\t\tappendIntEvent(events, changeHandlerID, %s.val)\n\t\t\t}\n\t\t}\n", bindVar, bindPrev, bindVar, bindVar, bindVar)
			}
		}

		// If container without explicit fn func() parameter, attach .Children(...)
		if w.IsContainer && !w.HasChildren {
			b.WriteString("\t\tel.Children(func() { b.replayChildren(c, r, events) })\n")
		}
		b.WriteString("\t\treturn el, true\n")
	}
	b.WriteString("\tdefault:\n\t\treturn ui.Element{}, false\n\t}\n}\n")

	return b.Bytes()
}

func writeGoDecode(b *bytes.Buffer, indent, varName string, p ParamInfo, enums map[string]*EnumType) {
	switch p.Kind {
	case "color":
		fmt.Fprintf(b, "%s%s := unpackColor(r.readU32())\n", indent, varName)
	case "enum":
		fmt.Fprintf(b, "%s%s := ui.%s(r.readI32())\n", indent, varName, p.EnumName)
	case "string_slice":
		fmt.Fprintf(b, "%s%s := r.readStringSlice()\n", indent, varName)
	case "scalar":
		switch p.GoType {
		case "bool":
			fmt.Fprintf(b, "%s%s := r.readByte() != 0\n", indent, varName)
		case "int":
			fmt.Fprintf(b, "%s%s := int(r.readI32())\n", indent, varName)
		case "int32":
			fmt.Fprintf(b, "%s%s := r.readI32()\n", indent, varName)
		case "uint8":
			fmt.Fprintf(b, "%s%s := r.readByte()\n", indent, varName)
		case "uint16":
			fmt.Fprintf(b, "%s%s := uint16(r.readI32())\n", indent, varName)
		case "uint32":
			fmt.Fprintf(b, "%s%s := r.readU32()\n", indent, varName)
		case "float32":
			fmt.Fprintf(b, "%s%s := r.readF32()\n", indent, varName)
		case "float64":
			fmt.Fprintf(b, "%s%s := float64(r.readF32())\n", indent, varName)
		case "string":
			fmt.Fprintf(b, "%s%s := r.readString()\n", indent, varName)
		}
	}
}

func fatalf(format string, args ...any) {
	fmt.Fprintf(os.Stderr, format+"\n", args...)
	os.Exit(1)
}

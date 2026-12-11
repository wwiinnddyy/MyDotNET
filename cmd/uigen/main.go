package main

import (
	"bytes"
	"flag"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
)

type ParamInfo struct {
	Name       string
	GoType     string
	Kind       string // scalar, color, length, number, weight, signal_string, signal_bool, signal_float64, signal_int, string_slice, children_fn
	Constraint string
}

type WidgetInfo struct {
	Op          uint16
	Name        string
	Params      []ParamInfo
	HasChildren bool
	BindKind    string // "", "string", "bool", "float32", "int"
	IsContainer bool
	ReturnsPtr  bool // *TextInputElement, *TextAreaElement
}

type ModifierInfo struct {
	Op      uint16
	Name    string
	IsStyle bool // true -> style.Name(...) applied via el.Style(...); false -> el.Name(...)
	Params  []ParamInfo
}

var knownContainerWidgets = map[string]bool{
	"Column": true, "Row": true, "Box": true, "Card": true, "Scroll": true,
	"ScrollView": true, "ZStack": true, "Form": true, "Accordion": true,
	"AccordionItem": true, "CheckboxGroup": true, "RadioGroup": true,
	"SidebarSection": true, "Stack": true, "Grid": true, "Wrap": true,
	"Center": true, "ScrollArea": true, "Panel": true, "Group": true,
	"Toolbar": true, "Sidebar": true, "Header": true, "Footer": true,
	"Popover": true, "Tooltip": true, "ButtonBase": true,
}

var skipWidgets = map[string]bool{
	"View": true, "WebView": true, "Textf": true, "Dynamic": true, "Show": true,
	"For": true, "Switch": false, "ErrorBoundary": true, "Portal": true,
	"Shortcut": true, "NewSignal": true, "NewMemo": true, "Effect": true,
	"NewTester": true,
}

var skipElementModifiers = map[string]bool{
	"Style": true, "Children": true, "Child": true, "OnClick": true, "OnChange": true,
	"OnSubmit": true, "OnKeyDown": true, "OnKeyUp": true, "OnHover": true, "OnFocus": true,
	"OnBlur": true, "OnScroll": true, "OnPointerDown": true, "OnPointerUp": true,
	"OnPointerMove": true, "OnContextMenu": true, "Key": true, "Ref": true, "Access": true,
	"Tooltip": true,
}

var skipStyleFuncs = map[string]bool{
	"Of": true, "When": true, "RGB": true, "RGBA": true, "Hex": true, "Oklch": true,
	"Px": true, "Pct": true, "Em": true, "Rem": true, "Fr": true,
	"Fill": true, "Center": true, "Bold": true,
}

func main() {
	mygoUIDir := flag.String("mygo-ui", "", "path to mygo/ui package directory")
	mygoStyleDir := flag.String("mygo-style", "", "path to mygo/style package directory")
	csOut := flag.String("cs-out", filepath.Join("dotnet", "src", "MyDotNET.UI", "Generated", "UiGenerated.g.cs"), "output path for C# generated UI SDK")
	goOut := flag.String("go-out", filepath.Join("internal", "uibridge", "replay_gen.go"), "output path for Go generated command replayer")
	flag.Parse()

	uiDir := resolvePkgDir(*mygoUIDir, "github.com/egoist/mygo/ui", filepath.Join("..", "mygo", "ui"))
	styleDir := resolvePkgDir(*mygoStyleDir, "github.com/egoist/mygo/style", filepath.Join("..", "mygo", "style"))

	uiFiles := parseDir(uiDir)
	styleFiles := parseDir(styleDir)

	var widgets []WidgetInfo
	var modifiers []ModifierInfo
	seenWidgets := map[string]bool{}
	seenModifiers := map[string]bool{}
	totalWidgets, skippedWidgets := 0, 0
	totalMods, skippedMods := 0, 0

	// 1. Scan mygo/ui for widgets and Element modifiers
	for _, f := range uiFiles {
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Name == nil || !ast.IsExported(fn.Name.Name) {
				continue
			}
			typeParams := collectTypeParams(fn.Type.TypeParams)

			// Element modifier method: func (e Element) Name(...) Element
			if fn.Recv != nil && len(fn.Recv.List) == 1 {
				if exprToString(fn.Recv.List[0].Type) != "Element" {
					continue
				}
				name := fn.Name.Name
				if seenModifiers[name] {
					continue
				}
				seenModifiers[name] = true
				totalMods++
				if skipElementModifiers[name] || !returnsSingle(fn.Type.Results, "Element") {
					skippedMods++
					continue
				}
				params, ok := parseSimpleParams(fn.Type.Params, typeParams)
				if !ok {
					skippedMods++
					continue
				}
				modifiers = append(modifiers, ModifierInfo{Name: name, IsStyle: false, Params: params})
				continue
			}

			// Top-level widget function: func Name(...) Element | *TextInputElement | *TextAreaElement
			if fn.Recv == nil {
				ret := singleReturnType(fn.Type.Results)
				isElem := ret == "Element"
				isPtrElem := ret == "*TextInputElement" || ret == "*TextAreaElement"
				if !isElem && !isPtrElem {
					continue
				}
				name := fn.Name.Name
				if seenWidgets[name] {
					continue
				}
				seenWidgets[name] = true
				totalWidgets++
				if skipWidgets[name] {
					skippedWidgets++
					continue
				}
				w, ok := parseWidget(name, fn.Type.Params, typeParams, isPtrElem)
				if !ok {
					skippedWidgets++
					continue
				}
				widgets = append(widgets, w)
			}
		}
	}

	// 2. Scan mygo/style for style.Attr helper functions (Width, Height, Gap, FontSize, TextColor, Background, ...)
	for _, f := range styleFiles {
		for _, decl := range f.Decls {
			fn, ok := decl.(*ast.FuncDecl)
			if !ok || fn.Recv != nil || fn.Name == nil || !ast.IsExported(fn.Name.Name) {
				continue
			}
			if singleReturnType(fn.Type.Results) != "Attr" {
				continue
			}
			name := fn.Name.Name
			if seenModifiers[name] || skipStyleFuncs[name] {
				continue
			}
			seenModifiers[name] = true
			totalMods++
			typeParams := collectTypeParams(fn.Type.TypeParams)
			params, ok := parseSimpleParams(fn.Type.Params, typeParams)
			if !ok || len(params) == 0 {
				skippedMods++
				continue
			}
			modifiers = append(modifiers, ModifierInfo{Name: name, IsStyle: true, Params: params})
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

	if err := os.MkdirAll(filepath.Dir(*csOut), 0o755); err != nil {
		fatalf("mkdir cs-out: %v", err)
	}
	if err := os.MkdirAll(filepath.Dir(*goOut), 0o755); err != nil {
		fatalf("mkdir go-out: %v", err)
	}

	if err := os.WriteFile(*csOut, generateCSharp(widgets, modifiers), 0o644); err != nil {
		fatalf("write cs-out: %v", err)
	}
	if err := os.WriteFile(*goOut, generateGo(widgets, modifiers), 0o644); err != nil {
		fatalf("write go-out: %v", err)
	}

	fmt.Printf("uigen complete (mygo reactive ui + style):\n")
	fmt.Printf("  Widgets:   %d generated / %d total (%d skipped)\n", len(widgets), totalWidgets, skippedWidgets)
	fmt.Printf("  Modifiers: %d generated / %d total (%d skipped)\n", len(modifiers), totalMods, skippedMods)
	fmt.Printf("  C# output: %s\n", *csOut)
	fmt.Printf("  Go output: %s\n", *goOut)
}

func resolvePkgDir(flagVal, pkgPath, fallback string) string {
	if flagVal != "" {
		return flagVal
	}
	out, err := exec.Command("go", "list", "-f", "{{.Dir}}", pkgPath).Output()
	if err == nil && strings.TrimSpace(string(out)) != "" {
		return strings.TrimSpace(string(out))
	}
	return fallback
}

func parseDir(dir string) []*ast.File {
	fset := token.NewFileSet()
	entries, err := os.ReadDir(dir)
	if err != nil {
		fatalf("read dir %s: %v", dir, err)
	}
	var files []*ast.File
	for _, e := range entries {
		name := e.Name()
		if e.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, 0)
		if err != nil {
			continue
		}
		files = append(files, f)
	}
	return files
}

func collectTypeParams(fl *ast.FieldList) map[string]string {
	m := map[string]string{}
	if fl == nil {
		return m
	}
	for _, f := range fl.List {
		constraint := exprToString(f.Type)
		for _, id := range f.Names {
			m[id.Name] = constraint
		}
	}
	return m
}

func singleReturnType(results *ast.FieldList) string {
	if results == nil || len(results.List) != 1 || len(results.List[0].Names) > 1 {
		return ""
	}
	return exprToString(results.List[0].Type)
}

func returnsSingle(results *ast.FieldList, want string) bool {
	return singleReturnType(results) == want
}

func parseSimpleParams(fl *ast.FieldList, typeParams map[string]string) ([]ParamInfo, bool) {
	if fl == nil {
		return nil, true
	}
	var out []ParamInfo
	idx := 0
	for _, field := range fl.List {
		t := exprToString(field.Type)
		if strings.HasPrefix(t, "...") {
			return nil, false
		}
		for _, n := range fieldNames(field, &idx) {
			p, ok := classifyParam(n, t, typeParams)
			if !ok {
				return nil, false
			}
			out = append(out, p)
		}
	}
	return out, true
}

func parseWidget(name string, fl *ast.FieldList, typeParams map[string]string, returnsPtr bool) (WidgetInfo, bool) {
	w := WidgetInfo{Name: name, ReturnsPtr: returnsPtr}
	if fl != nil {
		idx := 0
		type rawP struct{ name, typ string }
		var raw []rawP
		for _, field := range fl.List {
			t := exprToString(field.Type)
			if strings.HasPrefix(t, "...") {
				return WidgetInfo{}, false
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
			case "*Signal[string]":
				bindCount++
				if bindCount > 1 {
					return WidgetInfo{}, false
				}
				w.BindKind = "string"
				w.Params = append(w.Params, ParamInfo{Name: rp.name, GoType: rp.typ, Kind: "signal_string"})
				continue
			case "*Signal[bool]":
				bindCount++
				if bindCount > 1 {
					return WidgetInfo{}, false
				}
				w.BindKind = "bool"
				w.Params = append(w.Params, ParamInfo{Name: rp.name, GoType: rp.typ, Kind: "signal_bool"})
				continue
			case "*Signal[float64]":
				bindCount++
				if bindCount > 1 {
					return WidgetInfo{}, false
				}
				w.BindKind = "float32"
				w.Params = append(w.Params, ParamInfo{Name: rp.name, GoType: rp.typ, Kind: "signal_float64"})
				continue
			case "*Signal[int]":
				bindCount++
				if bindCount > 1 {
					return WidgetInfo{}, false
				}
				w.BindKind = "int"
				w.Params = append(w.Params, ParamInfo{Name: rp.name, GoType: rp.typ, Kind: "signal_int"})
				continue
			case "[]string":
				w.Params = append(w.Params, ParamInfo{Name: rp.name, GoType: rp.typ, Kind: "string_slice"})
				continue
			}
			p, ok := classifyParam(rp.name, rp.typ, typeParams)
			if !ok {
				return WidgetInfo{}, false
			}
			w.Params = append(w.Params, p)
		}
	}
	if knownContainerWidgets[name] {
		w.IsContainer = true
	}
	return w, true
}

func classifyParam(name, typ string, typeParams map[string]string) (ParamInfo, bool) {
	if constraint, isTP := typeParams[typ]; isTP {
		switch constraint {
		case "StringValue":
			return ParamInfo{Name: name, GoType: "string", Kind: "scalar", Constraint: constraint}, true
		case "BoolValue":
			return ParamInfo{Name: name, GoType: "bool", Kind: "scalar", Constraint: constraint}, true
		case "NumberValue":
			return ParamInfo{Name: name, GoType: "float32", Kind: "number", Constraint: constraint}, true
		case "LengthValue":
			return ParamInfo{Name: name, GoType: "float32", Kind: "length", Constraint: constraint}, true
		case "ColorValue":
			return ParamInfo{Name: name, GoType: "Color", Kind: "color", Constraint: constraint}, true
		case "IntValue":
			return ParamInfo{Name: name, GoType: "int", Kind: "scalar", Constraint: constraint}, true
		default:
			return ParamInfo{}, false
		}
	}
	switch typ {
	case "bool", "int", "int32", "uint8", "uint16", "uint32", "float32", "float64", "string":
		return ParamInfo{Name: name, GoType: typ, Kind: "scalar"}, true
	case "Color", "style.Color":
		return ParamInfo{Name: name, GoType: "Color", Kind: "color"}, true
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
	case *ast.IndexExpr:
		return exprToString(x.X) + "[" + exprToString(x.Index) + "]"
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

func csTypeForParam(p ParamInfo) string {
	switch p.Kind {
	case "color":
		return "UiColor"
	case "length", "number":
		return "float"
	case "signal_string":
		return "string"
	case "signal_bool":
		return "bool"
	case "signal_float64":
		return "float"
	case "signal_int":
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

func generateCSharp(widgets []WidgetInfo, modifiers []ModifierInfo) []byte {
	var b bytes.Buffer
	b.WriteString("// <auto-generated by cmd/uigen from mygo/ui + mygo/style/>\n")
	b.WriteString("#nullable enable\n")
	b.WriteString("using System;\n")
	b.WriteString("using System.Collections.Generic;\n")
	b.WriteString("using MyDotNET.Core;\n\n")
	b.WriteString("namespace MyDotNET.UI;\n\n")

	b.WriteString("public static class GeneratedWidgetOp\n{\n")
	for _, w := range widgets {
		fmt.Fprintf(&b, "    public const ushort %s = %d;\n", w.Name, w.Op)
	}
	b.WriteString("    public const ushort GoSlot = 0xFFFE;\n")
	b.WriteString("    public const ushort EndChildren = 0xFFFF;\n")
	b.WriteString("}\n\n")

	b.WriteString("public static class GeneratedModOp\n{\n")
	for _, m := range modifiers {
		fmt.Fprintf(&b, "    public const ushort %s = %d;\n", m.Name, m.Op)
	}
	b.WriteString("    public const ushort Fill = 0xFFF1;\n")
	b.WriteString("    public const ushort Center = 0xFFF2;\n")
	b.WriteString("    public const ushort Bold = 0xFFF3;\n")
	b.WriteString("}\n\n")

	b.WriteString("public static class GeneratedModifiers\n{\n")
	b.WriteString("    public static T Fill<T>(this T node) where T : ViewNode { node.AddModifier(GeneratedModOp.Fill, _ => {}); return node; }\n")
	b.WriteString("    public static T Center<T>(this T node) where T : ViewNode { node.AddModifier(GeneratedModOp.Center, _ => {}); return node; }\n")
	b.WriteString("    public static T Bold<T>(this T node) where T : ViewNode { node.AddModifier(GeneratedModOp.Bold, _ => {}); return node; }\n")
	for _, m := range modifiers {
		var sigParts []string
		for _, p := range m.Params {
			sigParts = append(sigParts, fmt.Sprintf("%s %s", csTypeForParam(p), safeCSIdent(p.Name)))
		}
		sig := ""
		if len(sigParts) > 0 {
			sig = ", " + strings.Join(sigParts, ", ")
		}
		fmt.Fprintf(&b, "    public static T %s<T>(this T node%s) where T : ViewNode\n    {\n", m.Name, sig)
		fmt.Fprintf(&b, "        node.AddModifier(GeneratedModOp.%s, buf => {\n", m.Name)
		for _, p := range m.Params {
			writeCSEncode(&b, "            ", p, safeCSIdent(p.Name))
		}
		b.WriteString("        });\n")
		b.WriteString("        return node;\n    }\n")
	}
	b.WriteString("}\n\n")

	for _, w := range widgets {
		baseClass := "ViewNode"
		if w.IsContainer {
			baseClass = "ContainerNode"
		}
		var ctorParams []string
		var fields []ParamInfo
		for _, p := range w.Params {
			if p.Kind == "children_fn" {
				continue
			}
			fields = append(fields, p)
			ctorParams = append(ctorParams, fmt.Sprintf("%s %s", csTypeForParam(p), safeCSIdent(p.Name)))
		}
		ctorParams = append(ctorParams, "string? key = null")

		fmt.Fprintf(&b, "public sealed class %s : %s\n{\n", w.Name, baseClass)
		for _, p := range fields {
			fmt.Fprintf(&b, "    private readonly %s _%s;\n", csTypeForParam(p), p.Name)
		}
		fmt.Fprintf(&b, "    public override ushort Opcode => GeneratedWidgetOp.%s;\n", w.Name)
		fmt.Fprintf(&b, "    internal override bool HasChildrenFlag => %v;\n", w.IsContainer)

		fmt.Fprintf(&b, "    public %s(%s)\n    {\n", w.Name, strings.Join(ctorParams, ", "))
		for _, p := range fields {
			fmt.Fprintf(&b, "        _%s = %s;\n", p.Name, safeCSIdent(p.Name))
		}
		b.WriteString("        if (!string.IsNullOrEmpty(key)) this.Key(key);\n")
		b.WriteString("    }\n")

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
			writeCSEncode(&b, "        ", p, "_"+p.Name)
		}
		b.WriteString("    }\n")
		b.WriteString("}\n\n")
	}

	return b.Bytes()
}

func writeCSEncode(b *bytes.Buffer, indent string, p ParamInfo, expr string) {
	switch p.Kind {
	case "color":
		fmt.Fprintf(b, "%sbuf.WriteUInt32(%s.Pack());\n", indent, expr)
	case "length", "number", "signal_float64":
		fmt.Fprintf(b, "%sbuf.WriteSingle(%s);\n", indent, expr)
	case "signal_string":
		fmt.Fprintf(b, "%sbuf.WriteString(%s);\n", indent, expr)
	case "signal_bool":
		fmt.Fprintf(b, "%sbuf.WriteByte(%s ? (byte)1 : (byte)0);\n", indent, expr)
	case "signal_int":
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

func generateGo(widgets []WidgetInfo, modifiers []ModifierInfo) []byte {
	var b bytes.Buffer
	b.WriteString("// Code generated by cmd/uigen from mygo/ui + mygo/style. DO NOT EDIT.\n\n")
	b.WriteString("package uibridge\n\n")
	b.WriteString("import (\n\t\"github.com/egoist/mygo/style\"\n\t\"github.com/egoist/mygo/ui\"\n)\n\n")

	b.WriteString("const (\n")
	b.WriteString("\topGoSlot      uint16 = 0xFFFE\n")
	b.WriteString("\topEndChildren uint16 = 0xFFFF\n")
	b.WriteString("\tmodFill       uint16 = 0xFFF1\n")
	b.WriteString("\tmodCenter     uint16 = 0xFFF2\n")
	b.WriteString("\tmodBold       uint16 = 0xFFF3\n")
	b.WriteString(")\n\n")

	b.WriteString("func applyGeneratedModifier(el ui.Element, modOp uint16, r *cmdReader) ui.Element {\n")
	b.WriteString("\tswitch modOp {\n")
	b.WriteString("\tcase modFill:\n\t\treturn el.Style(style.Of(style.Width(style.Fill), style.Height(style.Fill)))\n")
	b.WriteString("\tcase modCenter:\n\t\treturn el.Style(style.Of(style.Align(style.Center), style.Justify(style.Center)))\n")
	b.WriteString("\tcase modBold:\n\t\treturn el.Style(style.FontWeight(style.Bold))\n")
	for _, m := range modifiers {
		fmt.Fprintf(&b, "\tcase %d: // %s\n", m.Op, m.Name)
		var args []string
		for i, p := range m.Params {
			v := fmt.Sprintf("a%d", i)
			writeGoDecode(&b, "\t\t", v, p)
			args = append(args, v)
		}
		if m.IsStyle {
			fmt.Fprintf(&b, "\t\treturn el.Style(style.%s(%s))\n", m.Name, strings.Join(args, ", "))
		} else {
			fmt.Fprintf(&b, "\t\treturn el.%s(%s)\n", m.Name, strings.Join(args, ", "))
		}
	}
	b.WriteString("\tdefault:\n\t\treturn el\n\t}\n}\n\n")

	b.WriteString("func (b *Bridge) replayGeneratedWidget(op uint16, viewID uint32, stateKey string, hasClick bool, clickHandlerID uint32, changeKind byte, changeHandlerID uint32, hasChange bool, r *cmdReader, applyMods func(ui.Element) ui.Element) bool {\n")
	b.WriteString("\tswitch op {\n")
	for _, w := range widgets {
		fmt.Fprintf(&b, "\tcase %d: // %s\n", w.Op, w.Name)
		var callArgs []string
		for i, p := range w.Params {
			v := fmt.Sprintf("p%d", i)
			switch p.Kind {
			case "children_fn":
				callArgs = append(callArgs, "func() { b.replayChildren(viewID, r) }")
			case "signal_string":
				fmt.Fprintf(&b, "\t\tcsVal := r.readString()\n")
				fmt.Fprintf(&b, "\t\tsig := b.syncTextSignal(viewID, stateKey, csVal, hasChange && changeKind == eventChangeString, changeHandlerID)\n")
				callArgs = append(callArgs, "sig")
			case "signal_bool":
				fmt.Fprintf(&b, "\t\tcsVal := r.readByte() != 0\n")
				fmt.Fprintf(&b, "\t\tsig := b.syncBoolSignal(viewID, stateKey, csVal, hasChange && changeKind == eventChangeBool, changeHandlerID)\n")
				callArgs = append(callArgs, "sig")
			case "signal_float64":
				fmt.Fprintf(&b, "\t\tcsVal := float64(r.readF32())\n")
				fmt.Fprintf(&b, "\t\tsig := b.syncFloatSignal(viewID, stateKey, csVal, hasChange && changeKind == eventChangeFloat, changeHandlerID)\n")
				callArgs = append(callArgs, "sig")
			case "signal_int":
				fmt.Fprintf(&b, "\t\tcsVal := int(r.readI32())\n")
				fmt.Fprintf(&b, "\t\tsig := b.syncIntSignal(viewID, stateKey, csVal, hasChange && changeKind == eventChangeInt, changeHandlerID)\n")
				callArgs = append(callArgs, "sig")
			default:
				writeGoDecode(&b, "\t\t", v, p)
				callArgs = append(callArgs, v)
			}
		}

		if w.ReturnsPtr {
			fmt.Fprintf(&b, "\t\tptrEl := ui.%s(%s)\n", w.Name, strings.Join(callArgs, ", "))
			b.WriteString("\t\tel := applyMods(ptrEl.Element)\n")
		} else {
			fmt.Fprintf(&b, "\t\tel := applyMods(ui.%s(%s))\n", w.Name, strings.Join(callArgs, ", "))
		}
		b.WriteString("\t\tif hasClick {\n\t\t\tid := clickHandlerID\n\t\t\tel.OnClick(func() { b.emitClick(viewID, id) })\n\t\t}\n")
		if w.IsContainer && !w.HasChildren {
			b.WriteString("\t\tel.Children(func() { b.replayChildren(viewID, r) })\n")
		}
		b.WriteString("\t\treturn true\n")
	}
	b.WriteString("\tdefault:\n\t\treturn false\n\t}\n}\n")

	return b.Bytes()
}

func writeGoDecode(b *bytes.Buffer, indent, varName string, p ParamInfo) {
	switch p.Kind {
	case "color":
		fmt.Fprintf(b, "%s%s := unpackColor(r.readU32())\n", indent, varName)
	case "length", "number":
		fmt.Fprintf(b, "%s%s := r.readF32()\n", indent, varName)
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

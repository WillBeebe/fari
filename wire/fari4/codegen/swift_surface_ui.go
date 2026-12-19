package codegen

import (
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/surface"
)

func (e *swiftSurfEmitter) emitFrameAndRender(body []any) {
	intentName := e.prog.Intent
	inName := e.prog.Input

	e.line("    public struct Binding: Swift.Equatable, Swift.Hashable, Swift.Sendable, Swift.Codable {")
	e.line("        public let slot: Swift.UInt16")
	e.line("        public let key: Swift.String")
	e.line("        public let intent: %s", intentName)
	e.line("")
	e.line("        public init(slot: Swift.UInt16, key: Swift.String, intent: %s) {", intentName)
	e.line("            self.slot = slot")
	e.line("            self.key = key")
	e.line("            self.intent = intent")
	e.line("        }")
	e.line("")
	e.line("        internal func _encodeJSON(into out: inout Swift.String) throws {")
	e.line("            out.append(\"{\\\"slot\\\":\\(slot),\\\"key\\\":\")")
	e.line("            _appendJSONString(key, to: &out)")
	e.line("            out.append(\",\\\"intent\\\":\")")
	e.line("            try intent._encodeJSON(into: &out)")
	e.line("            out.append(\"}\")")
	e.line("        }")
	e.line("    }")
	e.line("")

	e.line("    public enum NodeKind: Swift.String, Swift.Equatable, Swift.Hashable, Swift.Sendable, Swift.Codable {")
	e.line("        case group")
	e.line("        case progress")
	e.line("        case button")
	e.line("        case image")
	e.line("        case text")
	e.line("    }")
	e.line("")

	e.line("    public struct Node: Swift.Equatable, Swift.Hashable, Swift.Sendable, Swift.Codable {")
	e.line("        public let kind: NodeKind")
	e.line("        public let key: Swift.String")
	e.line("        public let classes: [Swift.String]")
	e.line("        public let label: Swift.String?")
	e.line("        public let title: Swift.String?")
	e.line("        public let text: Swift.String?")
	e.line("        public let value: Swift.Int?")
	e.line("        public let max: Swift.Int?")
	e.line("        public let pressed: Swift.Bool?")
	e.line("        public let disabled: Swift.Bool")
	e.line("        public let bindingSlot: Swift.UInt16?")
	e.line("        public let children: [Node]")
	e.line("")
	e.line("        public init(")
	e.line("            kind: NodeKind,")
	e.line("            key: Swift.String,")
	e.line("            classes: [Swift.String] = [],")
	e.line("            label: Swift.String? = nil,")
	e.line("            title: Swift.String? = nil,")
	e.line("            text: Swift.String? = nil,")
	e.line("            value: Swift.Int? = nil,")
	e.line("            max: Swift.Int? = nil,")
	e.line("            pressed: Swift.Bool? = nil,")
	e.line("            disabled: Swift.Bool = false,")
	e.line("            bindingSlot: Swift.UInt16? = nil,")
	e.line("            children: [Node] = []")
	e.line("        ) {")
	e.line("            self.kind = kind")
	e.line("            self.key = key")
	e.line("            self.classes = classes")
	e.line("            self.label = label")
	e.line("            self.title = title")
	e.line("            self.text = text")
	e.line("            self.value = value")
	e.line("            self.max = max")
	e.line("            self.pressed = pressed")
	e.line("            self.disabled = disabled")
	e.line("            self.bindingSlot = bindingSlot")
	e.line("            self.children = children")
	e.line("        }")
	e.line("    }")
	e.line("")

	e.line("    public struct Frame: Swift.Equatable, Swift.Hashable, Swift.Sendable, Swift.Codable {")
	e.line("        public let nodes: [Node]")
	e.line("        public let bindings: [Binding]")
	e.line("")
	e.line("        public init(nodes: [Node] = [], bindings: [Binding] = []) {")
	e.line("            self.nodes = nodes")
	e.line("            self.bindings = bindings")
	e.line("        }")
	e.line("")
	e.line("        public func binding(for slot: Swift.UInt16) -> Binding? {")
	e.line("            let idx = Swift.Int(slot)")
	e.line("            guard idx >= 0 && idx < bindings.count && bindings[idx].slot == slot else {")
	e.line("                return bindings.first { $0.slot == slot }")
	e.line("            }")
	e.line("            return bindings[idx]")
	e.line("        }")
	e.line("    }")
	e.line("")

	e.line("    private static func _bumpElements(_ count: inout Swift.Int, depth: Swift.Int) throws {")
	e.line("        count += 1")
	e.line("        if count > %d { throw SurfaceError.budget(\"surface element count exceeds %d\") }", surface.MaxElements, surface.MaxElements)
	e.line("        if depth > %d { throw SurfaceError.budget(\"surface depth exceeds %d\") }", surface.MaxDepth, surface.MaxDepth)
	e.line("    }")
	e.line("")
	e.line("    private static func _appendBinding(key: Swift.String, intent: %s, to bindings: inout [Binding]) throws -> Swift.UInt16 {", intentName)
	e.line("        try intent.validate()")
	e.line("        if bindings.count >= %d { throw SurfaceError.budget(\"surface action count exceeds %d\") }", surface.MaxActions, surface.MaxActions)
	e.line("        let slot = Swift.UInt16(bindings.count)")
	e.line("        bindings.append(Binding(slot: slot, key: key, intent: intent))")
	e.line("        return slot")
	e.line("    }")
	e.line("")
	e.line("    private static func _checkFrameBudgets(elements: Swift.Int, bindings: [Binding]) throws {")
	e.line("        if elements > %d || bindings.count > %d {", surface.MaxElements, surface.MaxActions)
	e.line("            throw SurfaceError.budget(\"surface budget exceeded\")")
	e.line("        }")
	e.line("        var bindJSON = \"[\"")
	e.line("        for (i, b) in bindings.enumerated() {")
	e.line("            if i > 0 { bindJSON.append(\",\") }")
	e.line("            try b._encodeJSON(into: &bindJSON)")
	e.line("        }")
	e.line("        bindJSON.append(\"]\")")
	e.line("        if bindJSON.utf8.count > %d {", surface.MaxBindings)
	e.line("            throw SurfaceError.budget(\"surface bindings exceed %d bytes\")", surface.MaxBindings)
	e.line("        }")
	e.line("    }")
	e.line("")

	e.line("    public static func render(_ m: %s) throws -> Frame {", inName)
	e.line("        try m.validate()")
	e.line("        _ = try encodeModel(m)")
	e.line("        var _rootNodes: [Node] = []")
	e.line("        var _bindings: [Binding] = []")
	e.line("        var _elements: Swift.Int = 0")
	e.emitBodyNodes(body, "_rootNodes", 1, "        ")
	e.line("        try _checkFrameBudgets(elements: _elements, bindings: _bindings)")
	e.line("        return Frame(nodes: _rootNodes, bindings: _bindings)")
	e.line("    }")
	e.line("")
}

func (e *swiftSurfEmitter) swiftPath(path string) string {
	parts := strings.Split(path, ".")
	for n := len(parts); n >= 1; n-- {
		prefix := strings.Join(parts[:n], ".")
		if bound, ok := e.matchBindings[prefix]; ok {
			out := bound
			for _, field := range parts[n:] {
				out += "." + swiftSurfFieldDecl(field)
			}
			return out
		}
	}
	out := "m"
	if parts[0] == e.loop {
		out = "_item"
	}
	for _, field := range parts[1:] {
		out += "." + swiftSurfFieldDecl(field)
	}
	return out
}

func (e *swiftSurfEmitter) swiftValue(val any) string {
	switch x := val.(type) {
	case string:
		return swiftSurfQuote(x)
	case bool:
		return strconv.FormatBool(x)
	case float64:
		return strconv.FormatInt(int64(x), 10)
	case int:
		return strconv.Itoa(x)
	case []any:
		switch x[0] {
		case "get":
			return e.swiftPath(x[1].(string))
		case "lookup":
			return e.tables[x[1].(string)] + "(" + e.swiftPath(x[2].(string)) + ".fariTag)"
		case "flag":
			return fmt.Sprintf("_flag(%s, %s)", e.swiftPath(x[1].(string)), swiftSurfQuote(x[2].(string)))
		case "classes":
			parts := make([]string, 0, len(x)-1)
			for _, part := range x[1:] {
				parts = append(parts, e.swiftValue(part))
			}
			return "_classList([" + strings.Join(parts, ", ") + "])"
		}
	}
	panic("unrecognized checked surface value")
}

func (e *swiftSurfEmitter) swiftClassesExpr(val any) string {
	if arr, ok := val.([]any); ok && len(arr) > 0 && arr[0] == "classes" {
		return e.swiftValue(val)
	}
	return "_classList([" + e.swiftValue(val) + "])"
}

func swiftSurfCollectBodyPaths(nodes []any, out map[string]bool) {
	for _, child := range nodes {
		n, ok := child.([]any)
		if !ok || len(n) == 0 {
			continue
		}
		switch n[0] {
		case "nonempty", "when":
			if p, ok := n[1].(string); ok {
				out[p] = true
			}
			swiftSurfCollectBodyPaths(n[2].([]any), out)
		case "each":
			if p, ok := n[1].(string); ok {
				out[p] = true
			}
			if p, ok := n[3].(string); ok {
				out[p] = true
			}
			swiftSurfCollectBodyPaths(n[4].([]any), out)
		case "match":
			if p, ok := n[1].(string); ok {
				out[p] = true
			}
			arms := n[2].(map[string]any)
			for _, armBody := range arms {
				swiftSurfCollectBodyPaths(armBody.([]any), out)
			}
		case "el":
			attrs := n[2].(map[string]any)
			for _, v := range attrs {
				swiftSurfCollectValPaths(v, out)
			}
			swiftSurfCollectBodyPaths(n[3].([]any), out)
			if len(n) > 4 {
				act := n[4].([]any)
				if fields, ok := act[1].(map[string]any); ok {
					for _, fv := range fields {
						swiftSurfCollectValPaths(fv, out)
					}
				}
			}
		case "text":
			swiftSurfCollectValPaths(n[1], out)
		}
	}
}

func swiftSurfCollectValPaths(val any, out map[string]bool) {
	arr, ok := val.([]any)
	if !ok || len(arr) == 0 {
		return
	}
	switch arr[0] {
	case "get":
		if p, ok := arr[1].(string); ok {
			out[p] = true
		}
	case "lookup":
		if p, ok := arr[2].(string); ok {
			out[p] = true
		}
	case "flag":
		if p, ok := arr[1].(string); ok {
			out[p] = true
		}
	case "classes":
		for _, part := range arr[1:] {
			swiftSurfCollectValPaths(part, out)
		}
	}
}

func swiftSurfPathUsed(prefix string, used map[string]bool) bool {
	if used[prefix] {
		return true
	}
	dot := prefix + "."
	for p := range used {
		if strings.HasPrefix(p, dot) {
			return true
		}
	}
	return false
}

func (e *swiftSurfEmitter) resolveChoiceForPath(path string) (spec.ChoiceDefIR, bool) {
	parts := strings.Split(path, ".")
	var curType spec.Type
	if parts[0] == e.loop {
		curType = e.loopElemType()
	} else {
		curType = &spec.TNominal{ID: spec.NominalID{Name: e.prog.Input}}
	}
	for _, field := range parts[1:] {
		if curType == nil {
			return spec.ChoiceDefIR{}, false
		}
		u := e.unwrapType(curType)
		nom, ok := u.(*spec.TNominal)
		if !ok {
			return spec.ChoiceDefIR{}, false
		}
		if rd, ok := e.records[nom.ID.Name]; ok {
			var found spec.Type
			for _, f := range rd.Fields {
				if f.Name == field {
					found = f.Type
					break
				}
			}
			curType = found
			continue
		}
		if cd, ok := e.choices[nom.ID.Name]; ok {
			var found spec.Type
			for _, v := range cd.Variants {
				for _, f := range v.Fields {
					if f.Name == field {
						found = f.Type
						break
					}
				}
			}
			curType = found
			continue
		}
		return spec.ChoiceDefIR{}, false
	}
	if curType == nil {
		return spec.ChoiceDefIR{}, false
	}
	if nom, ok := e.unwrapType(curType).(*spec.TNominal); ok {
		cd, ok := e.choices[nom.ID.Name]
		return cd, ok
	}
	return spec.ChoiceDefIR{}, false
}

func (e *swiftSurfEmitter) resolvePathType(path string) spec.Type {
	parts := strings.Split(path, ".")
	var curType spec.Type = &spec.TNominal{ID: spec.NominalID{Name: e.prog.Input}}
	for _, field := range parts[1:] {
		if curType == nil {
			return nil
		}
		u := e.unwrapType(curType)
		nom, ok := u.(*spec.TNominal)
		if !ok {
			return nil
		}
		if rd, ok := e.records[nom.ID.Name]; ok {
			var found spec.Type
			for _, f := range rd.Fields {
				if f.Name == field {
					found = f.Type
					break
				}
			}
			curType = found
		} else {
			return nil
		}
	}
	return curType
}

func (e *swiftSurfEmitter) loopElemType() spec.Type {
	if e.loopWindowPath == "" {
		return nil
	}
	wt := e.resolvePathType(e.loopWindowPath)
	if wt == nil {
		return nil
	}
	if seq, ok := e.unwrapType(wt).(*spec.TSeq); ok {
		return seq.Elem
	}
	return nil
}

func (e *swiftSurfEmitter) emitBodyNodes(body []any, targetArr string, depth int, indent string) {
	for _, child := range body {
		n := child.([]any)
		switch n[0] {
		case "nonempty", "when":
			cond := e.swiftPath(n[1].(string))
			if n[0] == "nonempty" {
				cond = "!" + cond + ".isEmpty"
			}
			e.line("%sif %s {", indent, cond)
			e.emitBodyNodes(n[2].([]any), targetArr, depth, indent+"    ")
			e.line("%s}", indent)
		case "each":
			winPath := n[1].(string)
			e.line("%sdo {", indent)
			e.line("%s    var _seenKeys: Swift.Set<Swift.String> = []", indent)
			e.line("%s    for _item in %s {", indent, e.swiftPath(winPath))
			prevLoop := e.loop
			prevWin := e.loopWindowPath
			e.loop = n[2].(string)
			e.loopWindowPath = winPath
			e.line("%s        let _itemKey = %s", indent, e.swiftPath(n[3].(string)))
			e.line("%s        if _itemKey.isEmpty || _itemKey.utf8.count > 96 || _itemKey.utf8.first == 0x40 || !_seenKeys.insert(_itemKey).inserted {", indent)
			e.line("%s            throw SurfaceError.render(\"invalid or duplicate item key\")", indent)
			e.line("%s        }", indent)
			e.emitBodyNodes(n[4].([]any), targetArr, depth, indent+"        ")
			e.loop = prevLoop
			e.loopWindowPath = prevWin
			e.line("%s    }", indent)
			e.line("%s}", indent)
		case "match":
			path := n[1].(string)
			arms := n[2].(map[string]any)
			cd, hasCD := e.resolveChoiceForPath(path)
			e.matchCounter++
			mid := e.matchCounter
			e.line("%sswitch %s {", indent, e.swiftPath(path))
			for _, vName := range slices.Sorted(maps.Keys(arms)) {
				armBody := arms[vName].([]any)
				used := map[string]bool{}
				swiftSurfCollectBodyPaths(armBody, used)
				cname := swiftSurfCaseRef(vName)
				saved := map[string]string{}
				var fields []spec.FieldIR
				if hasCD {
					for _, v := range cd.Variants {
						if v.Name == vName {
							fields = v.Fields
							break
						}
					}
				}
				if len(fields) == 0 {
					e.line("%scase .%s:", indent, cname)
				} else {
					pats := make([]string, len(fields))
					for i, f := range fields {
						fullPath := path + "." + f.Name
						fdecl := swiftSurfFieldDecl(f.Name)
						if swiftSurfPathUsed(fullPath, used) {
							vvar := fmt.Sprintf("_m%d_%s", mid, swiftSurfFieldRaw(f.Name))
							pats[i] = fmt.Sprintf("%s: let %s", fdecl, vvar)
							saved[fullPath] = e.matchBindings[fullPath]
							e.matchBindings[fullPath] = vvar
						} else {
							pats[i] = fmt.Sprintf("%s: _", fdecl)
						}
					}
					e.line("%scase .%s(%s):", indent, cname, strings.Join(pats, ", "))
				}
				e.emitBodyNodes(armBody, targetArr, depth, indent+"    ")
				for k, old := range saved {
					if old == "" {
						delete(e.matchBindings, k)
					} else {
						e.matchBindings[k] = old
					}
				}
			}
			e.line("%s}", indent)
		case "el":
			e.emitElement(n, targetArr, depth, indent)
		case "text":
			// Handled directly inside button/text elements.
		default:
			panic("unrecognized checked surface node")
		}
	}
}

func (e *swiftSurfEmitter) emitElement(n []any, targetArr string, depth int, indent string) {
	tag := n[1].(string)
	attrs := n[2].(map[string]any)
	children := n[3].([]any)

	kind := "text"
	switch tag {
	case "div":
		kind = "group"
	case "progress":
		kind = "progress"
	case "button":
		kind = "button"
	case "span":
		if role, ok := attrs["role"].(string); ok && role == "img" {
			kind = "image"
		} else {
			kind = "text"
		}
	}

	keyExpr := swiftSurfQuote(fmt.Sprintf("@%d", e.ordinal))
	e.ordinal++
	if e.loop != "" {
		keyExpr = "_itemKey"
	}

	e.line("%sdo {", indent)
	in := indent + "    "
	e.line("%stry _bumpElements(&_elements, depth: %d)", in, depth)
	e.line("%slet _nodeKey: Swift.String = %s", in, keyExpr)

	classesExpr := "[]"
	if cls, ok := attrs["class"]; ok {
		classesExpr = e.swiftClassesExpr(cls)
	}

	labelExpr := "nil"
	if lbl, ok := attrs["aria-label"]; ok {
		e.line("%slet _label: Swift.String = %s", in, e.swiftValue(lbl))
		e.line("%sif _label.trimmingCharacters(in: .whitespacesAndNewlines).isEmpty {", in)
		e.line("%s    throw SurfaceError.render(\"blank accessible label\")", in)
		e.line("%s}", in)
		labelExpr = "_label"
	}

	titleExpr := "nil"
	if ttl, ok := attrs["title"]; ok {
		titleExpr = e.swiftValue(ttl)
	}

	textExpr := "nil"
	if kind == "text" || kind == "button" {
		for _, ch := range children {
			cn := ch.([]any)
			if cn[0] == "text" {
				textExpr = e.swiftValue(cn[1])
				break
			}
		}
	}

	valExpr := "nil"
	maxExpr := "nil"
	if kind == "progress" {
		if v, ok := attrs["value"]; ok {
			valExpr = e.swiftValue(v)
		}
		if mv, ok := attrs["max"]; ok {
			maxExpr = e.swiftValue(mv)
		}
	}

	pressedExpr := "nil"
	if pr, ok := attrs["aria-pressed"]; ok {
		pressedExpr = e.swiftValue(pr)
	}

	disabledExpr := "false"
	if dis, ok := attrs["disabled"]; ok {
		e.line("%slet _disabled: Swift.Bool = %s", in, e.swiftValue(dis))
		disabledExpr = "_disabled"
	}

	slotExpr := "nil"
	if len(n) > 4 {
		a := n[4].([]any)
		vName := a[0].(string)
		cd := e.choices[e.prog.Intent]
		cname := swiftSurfCaseRef(vName)
		var actExpr string
		if isNullaryChoice(cd) {
			actExpr = "." + cname
		} else {
			var vFields []spec.FieldIR
			for _, v := range cd.Variants {
				if v.Name == vName {
					vFields = v.Fields
					break
				}
			}
			if len(vFields) == 0 {
				actExpr = "." + cname
			} else {
				argMap := a[1].(map[string]any)
				args := make([]string, len(vFields))
				for i, f := range vFields {
					args[i] = fmt.Sprintf("%s: %s", swiftSurfFieldDecl(f.Name), e.swiftValue(argMap[f.Name]))
				}
				actExpr = fmt.Sprintf(".%s(%s)", cname, strings.Join(args, ", "))
			}
		}
		if disabledExpr != "false" {
			e.line("%svar _slot: Swift.UInt16? = nil", in)
			e.line("%sif !_disabled {", in)
			e.line("%s    _slot = try _appendBinding(key: _nodeKey, intent: %s, to: &_bindings)", in, actExpr)
			e.line("%s}", in)
		} else {
			e.line("%slet _slot: Swift.UInt16? = try _appendBinding(key: _nodeKey, intent: %s, to: &_bindings)", in, actExpr)
		}
		slotExpr = "_slot"
	}

	childrenExpr := "[]"
	if kind == "group" {
		childVar := fmt.Sprintf("_children_%d", depth)
		e.line("%svar %s: [Node] = []", in, childVar)
		e.emitBodyNodes(children, childVar, depth+1, in)
		childrenExpr = childVar
	}

	e.line("%s%s.append(Node(kind: .%s, key: _nodeKey, classes: %s, label: %s, title: %s, text: %s, value: %s, max: %s, pressed: %s, disabled: %s, bindingSlot: %s, children: %s))",
		in, targetArr, kind, classesExpr, labelExpr, titleExpr, textExpr, valExpr, maxExpr, pressedExpr, disabledExpr, slotExpr, childrenExpr)
	e.line("%s}", indent)
}

// emitUIAdapters emits the native Apple framework adapters inside the generated
// Swift surface namespace:
//   - #if canImport(Combine) @MainActor MachineStore: ObservableObject (when a machine is present)
//   - #if canImport(AppKit)  buildNSMenu(from:title:onIntent:) -> NSMenu
//   - #if canImport(SwiftUI) MenuContentView and SurfaceView
func (e *swiftSurfEmitter) emitUIAdapters() {
	if e.prog.Machine != nil {
		e.emitCombineStore()
	}
	e.emitAppKitMenu()
	e.emitSwiftUIViews()
}

func (e *swiftSurfEmitter) emitCombineStore() {
	m := e.prog.Machine
	initTag, _ := m.Initial["tag"].(string)
	initCase := swiftSurfCaseRef(initTag)
	stName := m.State
	intentName := e.prog.Intent

	e.line("    #if canImport(Combine)")
	e.line("    @MainActor")
	e.line("    public final class MachineStore: Combine.ObservableObject {")
	e.line("        @Combine.Published public private(set) var state: %s", stName)
	e.line("        @Combine.Published public private(set) var lastError: Swift.String?")
	e.line("")
	e.line("        public init(initial: %s = .%s) {", stName, initCase)
	e.line("            self.state = initial")
	e.line("            self.lastError = nil")
	e.line("        }")
	e.line("")
	e.line("        @discardableResult")
	e.line("        public func send(_ event: %s) -> Swift.Bool {", intentName)
	e.line("            do {")
	e.line("                self.state = try _Machine.update(self.state, event)")
	e.line("                self.lastError = nil")
	e.line("                return true")
	e.line("            } catch {")
	e.line("                self.lastError = Swift.String(describing: error)")
	e.line("                return false")
	e.line("            }")
	e.line("        }")
	e.line("")
	e.line("        public func dispatch(_ event: %s) throws {", intentName)
	e.line("            self.state = try _Machine.update(self.state, event)")
	e.line("            self.lastError = nil")
	e.line("        }")
	e.line("")
	e.line("        public func reset() {")
	e.line("            self.state = _Machine.initialState()")
	e.line("            self.lastError = nil")
	e.line("        }")
	e.line("    }")
	e.line("    #endif")
	e.line("")
}

func (e *swiftSurfEmitter) emitAppKitMenu() {
	intentName := e.prog.Intent

	e.line("    #if canImport(AppKit)")
	e.line("    @MainActor")
	e.line("    private final class _MenuActionTrampoline: Foundation.NSObject {")
	e.line("        static var assocKey: Swift.UInt8 = 0")
	e.line("        let intent: %s", intentName)
	e.line("        let handler: @MainActor (%s) -> Swift.Void", intentName)
	e.line("")
	e.line("        init(intent: %s, handler: @escaping @MainActor (%s) -> Swift.Void) {", intentName, intentName)
	e.line("            self.intent = intent")
	e.line("            self.handler = handler")
	e.line("        }")
	e.line("")
	e.line("        @objc func invoke(_ sender: Any?) {")
	e.line("            handler(intent)")
	e.line("        }")
	e.line("    }")
	e.line("")
	e.line("    @MainActor")
	e.line("    public static func buildNSMenu(")
	e.line("        from frame: Frame,")
	e.line("        title: Swift.String = \"\",")
	e.line("        onIntent: @escaping @MainActor (%s) -> Swift.Void", intentName)
	e.line("    ) -> AppKit.NSMenu {")
	e.line("        let menu = AppKit.NSMenu(title: title)")
	e.line("        menu.autoenablesItems = false")
	e.line("        var bindingsBySlot: [Swift.UInt16: Binding] = [:]")
	e.line("        bindingsBySlot.reserveCapacity(frame.bindings.count)")
	e.line("        for b in frame.bindings {")
	e.line("            bindingsBySlot[b.slot] = b")
	e.line("        }")
	e.line("        _appendNSMenuNodes(frame.nodes, to: menu, bindings: bindingsBySlot, onIntent: onIntent)")
	e.line("        return menu")
	e.line("    }")
	e.line("")
	e.line("    @MainActor")
	e.line("    private static func _appendNSMenuNodes(")
	e.line("        _ nodes: [Node],")
	e.line("        to menu: AppKit.NSMenu,")
	e.line("        bindings: [Swift.UInt16: Binding],")
	e.line("        onIntent: @escaping @MainActor (%s) -> Swift.Void", intentName)
	e.line("    ) {")
	e.line("        for node in nodes {")
	e.line("            switch node.kind {")
	e.line("            case .group:")
	e.line("                if _isMenuSection(node.classes) {")
	e.line("                    if let lbl = node.label, !lbl.isEmpty && !node.classes.contains(\"sr-only\") && !node.classes.contains(\"no-header\") {")
	e.line("                        menu.addItem(_makeSectionHeaderItem(lbl))")
	e.line("                    }")
	e.line("                    _appendNSMenuNodes(node.children, to: menu, bindings: bindings, onIntent: onIntent)")
	e.line("                } else if _isMenuInline(node.classes) {")
	e.line("                    _appendNSMenuNodes(node.children, to: menu, bindings: bindings, onIntent: onIntent)")
	e.line("                } else {")
	e.line("                    let subTitle = node.label ?? \"\"")
	e.line("                    let subMenu = AppKit.NSMenu(title: subTitle)")
	e.line("                    subMenu.autoenablesItems = false")
	e.line("                    _appendNSMenuNodes(node.children, to: subMenu, bindings: bindings, onIntent: onIntent)")
	e.line("                    let item = AppKit.NSMenuItem(title: subTitle, action: nil, keyEquivalent: \"\")")
	e.line("                    item.submenu = subMenu")
	e.line("                    item.isEnabled = !subMenu.items.isEmpty")
	e.line("                    menu.addItem(item)")
	e.line("                }")
	e.line("            case .button:")
	e.line("                let itemTitle = node.text ?? node.label ?? \"\"")
	e.line("                let item = AppKit.NSMenuItem(title: itemTitle, action: nil, keyEquivalent: \"\")")
	e.line("                if let tip = node.title {")
	e.line("                    item.toolTip = tip")
	e.line("                }")
	e.line("                item.state = (node.pressed == true) ? .on : .off")
	e.line("                if !node.disabled, let slot = node.bindingSlot, let binding = bindings[slot] {")
	e.line("                    let trampoline = _MenuActionTrampoline(intent: binding.intent, handler: onIntent)")
	e.line("                    item.target = trampoline")
	e.line("                    item.action = #selector(_MenuActionTrampoline.invoke(_:))")
	e.line("                    item.isEnabled = true")
	e.line("                    Foundation.objc_setAssociatedObject(item, &_MenuActionTrampoline.assocKey, trampoline, .OBJC_ASSOCIATION_RETAIN_NONATOMIC)")
	e.line("                } else {")
	e.line("                    item.isEnabled = false")
	e.line("                }")
	e.line("                menu.addItem(item)")
	e.line("            case .text:")
	e.line("                if _isMenuDivider(node.classes) {")
	e.line("                    menu.addItem(AppKit.NSMenuItem.separator())")
	e.line("                } else if _isMenuHeader(node.classes) {")
	e.line("                    menu.addItem(_makeSectionHeaderItem(node.text ?? \"\"))")
	e.line("                } else {")
	e.line("                    let item = AppKit.NSMenuItem(title: node.text ?? \"\", action: nil, keyEquivalent: \"\")")
	e.line("                    item.isEnabled = false")
	e.line("                    menu.addItem(item)")
	e.line("                }")
	e.line("            case .image:")
	e.line("                let item = AppKit.NSMenuItem(title: node.title ?? node.label ?? \"\", action: nil, keyEquivalent: \"\")")
	e.line("                item.toolTip = node.title")
	e.line("                item.isEnabled = false")
	e.line("                menu.addItem(item)")
	e.line("            case .progress:")
	e.line("                let item = AppKit.NSMenuItem(title: \"\\(node.label ?? \"Progress\"): \\(node.value ?? 0)/\\(node.max ?? 100)\", action: nil, keyEquivalent: \"\")")
	e.line("                item.isEnabled = false")
	e.line("                menu.addItem(item)")
	e.line("            }")
	e.line("        }")
	e.line("    }")
	e.line("")
	e.line("    @MainActor")
	e.line("    private static func _makeSectionHeaderItem(_ title: Swift.String) -> AppKit.NSMenuItem {")
	e.line("        if #available(macOS 14.0, *) {")
	e.line("            return AppKit.NSMenuItem.sectionHeader(title: title)")
	e.line("        }")
	e.line("        let item = AppKit.NSMenuItem(title: title, action: nil, keyEquivalent: \"\")")
	e.line("        item.isEnabled = false")
	e.line("        return item")
	e.line("    }")
	e.line("    #endif")
	e.line("")
}

func (e *swiftSurfEmitter) emitSwiftUIViews() {
	intentName := e.prog.Intent

	e.line("    private static func _isMenuSection(_ classes: [Swift.String]) -> Swift.Bool {")
	e.line("        classes.contains(\"section\") || classes.contains(\"menu-section\")")
	e.line("    }")
	e.line("")
	e.line("    private static func _isMenuInline(_ classes: [Swift.String]) -> Swift.Bool {")
	e.line("        classes.contains(\"inline\") || classes.contains(\"menu-root\") || classes.contains(\"menu\")")
	e.line("    }")
	e.line("")
	e.line("    private static func _isMenuDivider(_ classes: [Swift.String]) -> Swift.Bool {")
	e.line("        classes.contains(\"divider\") || classes.contains(\"separator\") || classes.contains(\"menu-divider\") || classes.contains(\"menu-separator\")")
	e.line("    }")
	e.line("")
	e.line("    private static func _isMenuHeader(_ classes: [Swift.String]) -> Swift.Bool {")
	e.line("        classes.contains(\"section-header\") || classes.contains(\"header\") || classes.contains(\"menu-header\")")
	e.line("    }")
	e.line("")

	e.line("    #if canImport(SwiftUI)")
	e.line("    public struct MenuContentView: SwiftUI.View {")
	e.line("        public let frame: Frame")
	e.line("        public let onIntent: @MainActor (%s) -> Swift.Void", intentName)
	e.line("")
	e.line("        public init(frame: Frame, onIntent: @escaping @MainActor (%s) -> Swift.Void) {", intentName)
	e.line("            self.frame = frame")
	e.line("            self.onIntent = onIntent")
	e.line("        }")
	e.line("")
	e.line("        public var body: some SwiftUI.View {")
	e.line("            _MenuNodesView(nodes: frame.nodes, frame: frame, onIntent: onIntent)")
	e.line("        }")
	e.line("    }")
	e.line("")
	e.line("    private struct _MenuNodesView: SwiftUI.View {")
	e.line("        let nodes: [Node]")
	e.line("        let frame: Frame")
	e.line("        let onIntent: @MainActor (%s) -> Swift.Void", intentName)
	e.line("")
	e.line("        var body: some SwiftUI.View {")
	e.line("            SwiftUI.ForEach(Swift.Array(nodes.enumerated()), id: \\.offset) { _, node in")
	e.line("                _MenuNodeView(node: node, frame: frame, onIntent: onIntent)")
	e.line("            }")
	e.line("        }")
	e.line("    }")
	e.line("")
	e.line("    private struct _MenuNodeView: SwiftUI.View {")
	e.line("        let node: Node")
	e.line("        let frame: Frame")
	e.line("        let onIntent: @MainActor (%s) -> Swift.Void", intentName)
	e.line("")
	e.line("        var body: some SwiftUI.View {")
	e.line("            switch node.kind {")
	e.line("            case .group:")
	e.line("                if _isMenuSection(node.classes) {")
	e.line("                    SwiftUI.Section(node.label ?? \"\") {")
	e.line("                        _MenuNodesView(nodes: node.children, frame: frame, onIntent: onIntent)")
	e.line("                    }")
	e.line("                } else if _isMenuInline(node.classes) {")
	e.line("                    _MenuNodesView(nodes: node.children, frame: frame, onIntent: onIntent)")
	e.line("                } else {")
	e.line("                    SwiftUI.Menu(node.label ?? \"\") {")
	e.line("                        _MenuNodesView(nodes: node.children, frame: frame, onIntent: onIntent)")
	e.line("                    }")
	e.line("                }")
	e.line("            case .button:")
	e.line("                let title = node.text ?? node.label ?? \"\"")
	e.line("                let binding = (!node.disabled) ? node.bindingSlot.flatMap { frame.binding(for: $0) } : nil")
	e.line("                SwiftUI.Button {")
	e.line("                    if let b = binding {")
	e.line("                        onIntent(b.intent)")
	e.line("                    }")
	e.line("                } label: {")
	e.line("                    if node.pressed == true {")
	e.line("                        SwiftUI.Label(title, systemImage: \"checkmark\")")
	e.line("                    } else {")
	e.line("                        SwiftUI.Text(title)")
	e.line("                    }")
	e.line("                }")
	e.line("                .disabled(node.disabled || binding == nil)")
	e.line("                .accessibilityLabel(node.label ?? title)")
	e.line("            case .text:")
	e.line("                if _isMenuDivider(node.classes) {")
	e.line("                    SwiftUI.Divider()")
	e.line("                } else {")
	e.line("                    SwiftUI.Text(node.text ?? \"\")")
	e.line("                }")
	e.line("            case .image:")
	e.line("                SwiftUI.Text(node.title ?? node.label ?? \"\")")
	e.line("                    .accessibilityLabel(node.label ?? \"\")")
	e.line("            case .progress:")
	e.line("                SwiftUI.Text(\"\\(node.label ?? \"Progress\"): \\(node.value ?? 0)/\\(node.max ?? 100)\")")
	e.line("            }")
	e.line("        }")
	e.line("    }")
	e.line("")
	e.line("    public struct SurfaceView: SwiftUI.View {")
	e.line("        public let frame: Frame")
	e.line("        public let onIntent: @MainActor (%s) -> Swift.Void", intentName)
	e.line("")
	e.line("        public init(frame: Frame, onIntent: @escaping @MainActor (%s) -> Swift.Void) {", intentName)
	e.line("            self.frame = frame")
	e.line("            self.onIntent = onIntent")
	e.line("        }")
	e.line("")
	e.line("        public var body: some SwiftUI.View {")
	e.line("            SwiftUI.VStack(alignment: .leading, spacing: 6) {")
	e.line("                _SurfaceNodesView(nodes: frame.nodes, frame: frame, onIntent: onIntent)")
	e.line("            }")
	e.line("        }")
	e.line("    }")
	e.line("")
	e.line("    private struct _SurfaceNodesView: SwiftUI.View {")
	e.line("        let nodes: [Node]")
	e.line("        let frame: Frame")
	e.line("        let onIntent: @MainActor (%s) -> Swift.Void", intentName)
	e.line("")
	e.line("        var body: some SwiftUI.View {")
	e.line("            SwiftUI.ForEach(Swift.Array(nodes.enumerated()), id: \\.offset) { _, node in")
	e.line("                _SurfaceNodeView(node: node, frame: frame, onIntent: onIntent)")
	e.line("            }")
	e.line("        }")
	e.line("    }")
	e.line("")
	e.line("    private struct _SurfaceNodeView: SwiftUI.View {")
	e.line("        let node: Node")
	e.line("        let frame: Frame")
	e.line("        let onIntent: @MainActor (%s) -> Swift.Void", intentName)
	e.line("")
	e.line("        var body: some SwiftUI.View {")
	e.line("            switch node.kind {")
	e.line("            case .group:")
	e.line("                SwiftUI.VStack(alignment: .leading, spacing: 4) {")
	e.line("                    _SurfaceNodesView(nodes: node.children, frame: frame, onIntent: onIntent)")
	e.line("                }")
	e.line("                .accessibilityElement(children: .contain)")
	e.line("                .accessibilityLabel(node.label ?? \"\")")
	e.line("            case .progress:")
	e.line("                SwiftUI.ProgressView(value: Swift.Double(node.value ?? 0), total: Swift.Double(Swift.max(1, node.max ?? 1)))")
	e.line("                    .accessibilityLabel(node.label ?? \"\")")
	e.line("            case .button:")
	e.line("                let title = node.text ?? node.label ?? \"\"")
	e.line("                let binding = (!node.disabled) ? node.bindingSlot.flatMap { frame.binding(for: $0) } : nil")
	e.line("                SwiftUI.Button {")
	e.line("                    if let b = binding {")
	e.line("                        onIntent(b.intent)")
	e.line("                    }")
	e.line("                } label: {")
	e.line("                    SwiftUI.Text(title)")
	e.line("                }")
	e.line("                .disabled(node.disabled || binding == nil)")
	e.line("                .accessibilityLabel(node.label ?? title)")
	e.line("                .help(node.title ?? \"\")")
	e.line("            case .image:")
	e.line("                SwiftUI.Text(node.title ?? node.label ?? \"\")")
	e.line("                    .accessibilityLabel(node.label ?? \"\")")
	e.line("                    .accessibilityAddTraits(.isImage)")
	e.line("            case .text:")
	e.line("                if _isMenuDivider(node.classes) {")
	e.line("                    SwiftUI.Divider()")
	e.line("                } else {")
	e.line("                    SwiftUI.Text(node.text ?? \"\")")
	e.line("                }")
	e.line("            }")
	e.line("        }")
	e.line("    }")
	e.line("    #endif")
	e.line("")
}

func (e *swiftSurfEmitter) emitRuntimeHelpers() {
	e.out.WriteString(swiftSurfRuntimeHelpers)
}

const swiftSurfRuntimeHelpers = `
    private struct _DynamicCodingKey: Swift.CodingKey {
        var stringValue: Swift.String
        var intValue: Swift.Int? { nil }
        init(stringValue: Swift.String) { self.stringValue = stringValue }
        init?(intValue: Swift.Int) { nil }
    }

    private static func _flag(_ on: Swift.Bool, _ token: Swift.String) -> Swift.String {
        on ? token : ""
    }

    private static func _classList(_ parts: [Swift.String]) -> [Swift.String] {
        var out: [Swift.String] = []
        out.reserveCapacity(parts.count)
        for p in parts where !p.isEmpty {
            out.append(p)
        }
        return out
    }

    private static func _validateRange(_ v: Swift.Int, min: Swift.Int, max: Swift.Int, field: Swift.String) throws {
        if v < min || v > max {
            throw SurfaceError.validation("\(field) value \(v) outside [\(min),\(max)]")
        }
    }

    private static func _validateAscii(_ s: Swift.String, minBytes: Swift.Int, maxBytes: Swift.Int, field: Swift.String) throws {
        let count = s.utf8.count
        if count < minBytes || count > maxBytes {
            throw SurfaceError.validation("\(field) length \(count) outside [\(minBytes),\(maxBytes)]")
        }
        for b in s.utf8 {
            if b == 0 || b == 13 {
                throw SurfaceError.validation("\(field) contains NUL or carriage return")
            }
            if b > 0x7F {
                throw SurfaceError.validation("\(field) contains non-ASCII byte")
            }
        }
    }

    private static func _validateUtf8(_ s: Swift.String, minBytes: Swift.Int, maxBytes: Swift.Int, field: Swift.String) throws {
        let count = s.utf8.count
        if count < minBytes || count > maxBytes {
            throw SurfaceError.validation("\(field) length \(count) outside [\(minBytes),\(maxBytes)]")
        }
        for b in s.utf8 {
            if b == 0 || b == 13 {
                throw SurfaceError.validation("\(field) contains NUL or carriage return")
            }
        }
    }

    private static func _appendJSONString(_ s: Swift.String, to out: inout Swift.String) {
        out.append("\"")
        for scalar in s.unicodeScalars {
            switch scalar.value {
            case 0x22: out.append("\\\"")
            case 0x5C: out.append("\\\\")
            case 0x08: out.append("\\b")
            case 0x0C: out.append("\\f")
            case 0x0A: out.append("\\n")
            case 0x0D: out.append("\\r")
            case 0x09: out.append("\\t")
            case 0x00..<0x20:
                let hex = Swift.String(scalar.value, radix: 16, uppercase: false)
                out.append("\\u" + Swift.String(repeating: "0", count: 4 - hex.count) + hex)
            default:
                out.unicodeScalars.append(scalar)
            }
        }
        out.append("\"")
    }

    internal enum _JSONValue {
        case bool(Swift.Bool)
        case int(Swift.Int)
        case string(Swift.String)
        case array([_JSONValue])
        case object([Swift.String: _JSONValue])
    }

    private static func _expectBool(_ v: _JSONValue, field: Swift.String) throws -> Swift.Bool {
        guard case .bool(let b) = v else { throw SurfaceError.boundary("expected Bool for \(field)") }
        return b
    }

    private static func _expectInt(_ v: _JSONValue, field: Swift.String) throws -> Swift.Int {
        guard case .int(let n) = v else { throw SurfaceError.boundary("expected integer for \(field)") }
        return n
    }

    private static func _expectString(_ v: _JSONValue, field: Swift.String) throws -> Swift.String {
        guard case .string(let s) = v else { throw SurfaceError.boundary("expected String for \(field)") }
        return s
    }

    private static func _expectArray(_ v: _JSONValue, field: Swift.String) throws -> [_JSONValue] {
        guard case .array(let a) = v else { throw SurfaceError.boundary("expected Array for \(field)") }
        return a
    }

    private static func _expectObject(_ v: _JSONValue, field: Swift.String) throws -> [Swift.String: _JSONValue] {
        guard case .object(let o) = v else { throw SurfaceError.boundary("expected Object for \(field)") }
        return o
    }

    private static func _isValidUTF8(_ bytes: [Swift.UInt8]) -> Swift.Bool {
        var i = 0
        let n = bytes.count
        while i < n {
            let b0 = bytes[i]
            if b0 < 0x80 {
                i += 1
            } else if b0 >= 0xC2 && b0 <= 0xDF {
                guard i + 1 < n, (bytes[i + 1] & 0xC0) == 0x80 else { return false }
                i += 2
            } else if b0 >= 0xE0 && b0 <= 0xEF {
                guard i + 2 < n else { return false }
                let b1 = bytes[i + 1], b2 = bytes[i + 2]
                guard (b1 & 0xC0) == 0x80, (b2 & 0xC0) == 0x80 else { return false }
                if b0 == 0xE0 && b1 < 0xA0 { return false }
                if b0 == 0xED && b1 >= 0xA0 { return false }
                i += 3
            } else if b0 >= 0xF0 && b0 <= 0xF4 {
                guard i + 3 < n else { return false }
                let b1 = bytes[i + 1], b2 = bytes[i + 2], b3 = bytes[i + 3]
                guard (b1 & 0xC0) == 0x80, (b2 & 0xC0) == 0x80, (b3 & 0xC0) == 0x80 else { return false }
                if b0 == 0xF0 && b1 < 0x90 { return false }
                if b0 == 0xF4 && b1 >= 0x90 { return false }
                i += 4
            } else {
                return false
            }
        }
        return true
    }

    private static func _parseStrictJSON(_ data: Foundation.Data, limit: Swift.Int) throws -> _JSONValue {
        if data.count > limit {
            throw SurfaceError.boundary("surface value exceeds byte limit \(limit)")
        }
        let bytes = Swift.Array(data)
        if !_isValidUTF8(bytes) {
            throw SurfaceError.boundary("invalid UTF-8 in surface JSON")
        }
        var parser = _StrictJSONParser(bytes: bytes)
        let val = try parser.parseValue(depth: 0)
        parser.skipWS()
        if parser.pos != bytes.count {
            throw SurfaceError.boundary("trailing content in surface JSON")
        }
        return val
    }

    private struct _StrictJSONParser {
        let bytes: [Swift.UInt8]
        var pos: Swift.Int = 0

        mutating func skipWS() {
            while pos < bytes.count {
                switch bytes[pos] {
                case 0x20, 0x09, 0x0A, 0x0D: pos += 1
                default: return
                }
            }
        }

        mutating func parseValue(depth: Swift.Int) throws -> _JSONValue {
            if depth > 64 {
                throw SurfaceError.boundary("JSON nesting depth exceeds limit")
            }
            skipWS()
            guard pos < bytes.count else {
                throw SurfaceError.boundary("unexpected end of JSON")
            }
            switch bytes[pos] {
            case 0x7B: return try parseObject(depth: depth + 1)
            case 0x5B: return try parseArray(depth: depth + 1)
            case 0x22: return .string(try parseString())
            case 0x74:
                try expectLiteral([0x74, 0x72, 0x75, 0x65])
                return .bool(true)
            case 0x66:
                try expectLiteral([0x66, 0x61, 0x6C, 0x73, 0x65])
                return .bool(false)
            case 0x6E:
                throw SurfaceError.boundary("null is not a surface value")
            case 0x30...0x39:
                return .int(try parseUint())
            default:
                throw SurfaceError.boundary("invalid JSON value")
            }
        }

        mutating func expectLiteral(_ lit: [Swift.UInt8]) throws {
            guard pos + lit.count <= bytes.count else {
                throw SurfaceError.boundary("unexpected end of JSON literal")
            }
            for i in 0..<lit.count {
                if bytes[pos + i] != lit[i] {
                    throw SurfaceError.boundary("invalid JSON literal")
                }
            }
            pos += lit.count
        }

        mutating func parseUint() throws -> Swift.Int {
            let start = pos
            if bytes[pos] == 0x30 {
                pos += 1
                if pos < bytes.count && bytes[pos] >= 0x30 && bytes[pos] <= 0x39 {
                    throw SurfaceError.boundary("leading zero in JSON number")
                }
            } else {
                while pos < bytes.count && bytes[pos] >= 0x30 && bytes[pos] <= 0x39 {
                    pos += 1
                }
            }
            if pos < bytes.count && (bytes[pos] == 0x2E || bytes[pos] == 0x65 || bytes[pos] == 0x45) {
                throw SurfaceError.boundary("non-integer JSON number")
            }
            let slice = bytes[start..<pos]
            var acc: Swift.UInt64 = 0
            for b in slice {
                let d = Swift.UInt64(b - 0x30)
                let (m, ov1) = acc.multipliedReportingOverflow(by: 10)
                let (s, ov2) = m.addingReportingOverflow(d)
                if ov1 || ov2 || s > 9_007_199_254_740_991 {
                    throw SurfaceError.boundary("integer out of exact range")
                }
                acc = s
            }
            return Swift.Int(acc)
        }

        mutating func parseHex4() throws -> Swift.UInt32 {
            guard pos + 4 <= bytes.count else {
                throw SurfaceError.boundary("truncated unicode escape")
            }
            var val: Swift.UInt32 = 0
            for _ in 0..<4 {
                let b = bytes[pos]
                pos += 1
                val <<= 4
                switch b {
                case 0x30...0x39: val |= Swift.UInt32(b - 0x30)
                case 0x61...0x66: val |= Swift.UInt32(b - 0x61 + 10)
                case 0x41...0x46: val |= Swift.UInt32(b - 0x41 + 10)
                default: throw SurfaceError.boundary("invalid hex escape")
                }
            }
            return val
        }

        mutating func parseString() throws -> Swift.String {
            guard pos < bytes.count && bytes[pos] == 0x22 else {
                throw SurfaceError.boundary("expected string")
            }
            pos += 1
            var out: [Swift.UInt8] = []
            while pos < bytes.count {
                let b = bytes[pos]
                if b == 0x22 {
                    pos += 1
                    guard let s = Swift.String(bytes: out, encoding: .utf8) else {
                        throw SurfaceError.boundary("invalid UTF-8 string")
                    }
                    return s
                }
                if b < 0x20 {
                    throw SurfaceError.boundary("unescaped control character in JSON string")
                }
                if b != 0x5C {
                    out.append(b)
                    pos += 1
                    continue
                }
                pos += 1
                guard pos < bytes.count else {
                    throw SurfaceError.boundary("unterminated string escape")
                }
                let esc = bytes[pos]
                pos += 1
                switch esc {
                case 0x22: out.append(0x22)
                case 0x5C: out.append(0x5C)
                case 0x2F: out.append(0x2F)
                case 0x62: out.append(0x08)
                case 0x66: out.append(0x0C)
                case 0x6E: out.append(0x0A)
                case 0x74: out.append(0x09)
                case 0x72:
                    throw SurfaceError.boundary("carriage return in surface value")
                case 0x75:
                    let u1 = try parseHex4()
                    if u1 == 0 || u1 == 13 {
                        throw SurfaceError.boundary("NUL or carriage return in surface value")
                    }
                    let scalarVal: Swift.UInt32
                    if u1 >= 0xD800 && u1 <= 0xDBFF {
                        guard pos + 2 <= bytes.count && bytes[pos] == 0x5C && bytes[pos + 1] == 0x75 else {
                            throw SurfaceError.boundary("unpaired surrogate")
                        }
                        pos += 2
                        let u2 = try parseHex4()
                        guard u2 >= 0xDC00 && u2 <= 0xDFFF else {
                            throw SurfaceError.boundary("unpaired surrogate")
                        }
                        scalarVal = 0x10000 + ((u1 - 0xD800) << 10) + (u2 - 0xDC00)
                    } else if u1 >= 0xDC00 && u1 <= 0xDFFF {
                        throw SurfaceError.boundary("unpaired surrogate")
                    } else {
                        scalarVal = u1
                    }
                    guard let sc = Swift.UnicodeScalar(scalarVal) else {
                        throw SurfaceError.boundary("invalid unicode scalar")
                    }
                    for ub in Swift.String(sc).utf8 {
                        out.append(ub)
                    }
                default:
                    throw SurfaceError.boundary("invalid JSON escape")
                }
            }
            throw SurfaceError.boundary("unterminated JSON string")
        }

        mutating func parseArray(depth: Swift.Int) throws -> _JSONValue {
            pos += 1 // '['
            skipWS()
            var items: [_JSONValue] = []
            if pos < bytes.count && bytes[pos] == 0x5D {
                pos += 1
                return .array(items)
            }
            while true {
                items.append(try parseValue(depth: depth))
                skipWS()
                guard pos < bytes.count else {
                    throw SurfaceError.boundary("unterminated JSON array")
                }
                if bytes[pos] == 0x5D {
                    pos += 1
                    return .array(items)
                }
                guard bytes[pos] == 0x2C else {
                    throw SurfaceError.boundary("expected ',' or ']' in JSON array")
                }
                pos += 1
            }
        }

        mutating func parseObject(depth: Swift.Int) throws -> _JSONValue {
            pos += 1 // '{'
            skipWS()
            var dict: [Swift.String: _JSONValue] = [:]
            if pos < bytes.count && bytes[pos] == 0x7D {
                pos += 1
                return .object(dict)
            }
            while true {
                skipWS()
                let key = try parseString()
                if dict[key] != nil {
                    throw SurfaceError.boundary("duplicate key '\(key)' in JSON object")
                }
                skipWS()
                guard pos < bytes.count && bytes[pos] == 0x3A else {
                    throw SurfaceError.boundary("expected ':' after object key")
                }
                pos += 1
                let val = try parseValue(depth: depth)
                dict[key] = val
                skipWS()
                guard pos < bytes.count else {
                    throw SurfaceError.boundary("unterminated JSON object")
                }
                if bytes[pos] == 0x7D {
                    pos += 1
                    return .object(dict)
                }
                guard bytes[pos] == 0x2C else {
                    throw SurfaceError.boundary("expected ',' or '}' in JSON object")
                }
                pos += 1
            }
        }
    }
`

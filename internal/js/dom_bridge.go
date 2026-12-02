package js

import (
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/cinderflaer/cobalt/internal/dom"
	"github.com/cinderflaer/cobalt/internal/html"
	"github.com/dop251/goja"
)

func init() {
	installDOMBridgeHook = installDOMBridge
	dispatchDocEventHook = dispatchDocEvent
}

// Cookie jar limits (per page, isolated).
const (
	maxCookies     = 64
	maxCookieBytes = 4096
)

// bridgeState is the closure-owned state of one page's DOM bridge. Go structs
// are never exposed to JS: wrapper objects are mapped to NodeIDs through the
// private ids map which JS code cannot reach or forge.
type bridgeState struct {
	r  *pageRuntime
	vm *goja.Runtime

	ids map[*goja.Object]dom.NodeID

	nodeProto, elemProto, textProto, commentProto, fragProto, doctypeProto, docProto *goja.Object
	tagProtos                                                                        map[string]*goja.Object

	classLists map[dom.NodeID]*goja.Object
	styles     map[dom.NodeID]*goja.Object
	datasets   map[dom.NodeID]*goja.Object

	active dom.NodeID
}

// ---------------------------------------------------------------------------
// small goja helpers (shared with globals.go)
// ---------------------------------------------------------------------------

func defMethod(vm *goja.Runtime, o *goja.Object, name string, fn func(call goja.FunctionCall) goja.Value) {
	_ = o.DefineDataProperty(name, vm.ToValue(fn), goja.FLAG_TRUE, goja.FLAG_TRUE, goja.FLAG_FALSE)
}

func defAccessor(vm *goja.Runtime, o *goja.Object, name string, get, set func(call goja.FunctionCall) goja.Value) {
	var g, s goja.Value
	if get != nil {
		g = vm.ToValue(get)
	}
	if set != nil {
		s = vm.ToValue(set)
	}
	_ = o.DefineAccessorProperty(name, g, s, goja.FLAG_TRUE, goja.FLAG_FALSE)
}

func defConst(o *goja.Object, name string, v goja.Value) {
	_ = o.DefineDataProperty(name, v, goja.FLAG_FALSE, goja.FLAG_FALSE, goja.FLAG_TRUE)
}

func defValue(o *goja.Object, name string, v goja.Value) {
	_ = o.DefineDataProperty(name, v, goja.FLAG_TRUE, goja.FLAG_TRUE, goja.FLAG_FALSE)
}

// newNamedError builds a JS Error object with the given name (DOMException style).
func newNamedError(vm *goja.Runtime, name, msg string) *goja.Object {
	ctor, ok := goja.AssertConstructor(vm.Get("Error"))
	var o *goja.Object
	if ok {
		if obj, err := ctor(nil, vm.ToValue(msg)); err == nil {
			o = obj
		}
	}
	if o == nil {
		o = vm.NewGoError(fmt.Errorf("%s", msg))
	}
	_ = o.Set("name", name)
	return o
}

func throwNamed(vm *goja.Runtime, name, msg string) {
	panic(newNamedError(vm, name, msg))
}

func isNullish(v goja.Value) bool {
	return v == nil || goja.IsUndefined(v) || goja.IsNull(v)
}

func argStr(call goja.FunctionCall, i int) string {
	return call.Argument(i).String()
}

// ---------------------------------------------------------------------------
// pure DOM tree helpers
// ---------------------------------------------------------------------------

func isConnected(doc *dom.Document, id dom.NodeID) bool {
	for cur, n := id, 0; cur != dom.NoNode; n++ {
		if cur == doc.Root {
			return true
		}
		nd := doc.Node(cur)
		if nd == nil || n > 1<<20 {
			return false
		}
		cur = nd.Parent
	}
	return false
}

func isInclusiveAncestor(doc *dom.Document, anc, id dom.NodeID) bool {
	for cur := id; cur != dom.NoNode; {
		if cur == anc {
			return true
		}
		nd := doc.Node(cur)
		if nd == nil {
			return false
		}
		cur = nd.Parent
	}
	return false
}

func indexSubtree(doc *dom.Document, id dom.NodeID) {
	doc.Walk(id, func(n dom.NodeID) bool {
		nd := &doc.Nodes[n]
		if nd.Type == dom.ElementNode && nd.ElemID != "" {
			cur, ok := doc.IDIndex[nd.ElemID]
			if !ok || cur == n || !doc.Valid(cur) || !isConnected(doc, cur) {
				doc.IDIndex[nd.ElemID] = n
			}
		}
		return true
	})
}

func unindexSubtree(doc *dom.Document, id dom.NodeID) {
	doc.Walk(id, func(n dom.NodeID) bool {
		nd := &doc.Nodes[n]
		if nd.Type == dom.ElementNode && nd.ElemID != "" {
			if cur, ok := doc.IDIndex[nd.ElemID]; ok && cur == n {
				delete(doc.IDIndex, nd.ElemID)
			}
		}
		return true
	})
}

// unlinkNode unlinks id from its parent and siblings (pure pointer surgery).
func unlinkNode(doc *dom.Document, id dom.NodeID) {
	n := &doc.Nodes[id]
	p := n.Parent
	if p == dom.NoNode {
		return
	}
	prev, next := n.PrevSibling, n.NextSibling
	if prev != dom.NoNode {
		doc.Nodes[prev].NextSibling = next
	} else {
		doc.Nodes[p].FirstChild = next
	}
	if next != dom.NoNode {
		doc.Nodes[next].PrevSibling = prev
	} else {
		doc.Nodes[p].LastChild = prev
	}
	n.Parent, n.PrevSibling, n.NextSibling = dom.NoNode, dom.NoNode, dom.NoNode
}

// detachNode unlinks id from the tree WITHOUT marking it Removed so JS may
// re-append it later. If the node was connected, its subtree's ids are removed
// from doc.IDIndex.
func detachNode(doc *dom.Document, id dom.NodeID) {
	if id < 0 || int(id) >= len(doc.Nodes) || id == doc.Root {
		return
	}
	if doc.Nodes[id].Parent == dom.NoNode {
		return
	}
	connected := isConnected(doc, id)
	unlinkNode(doc, id)
	if connected {
		unindexSubtree(doc, id)
	}
}

// linkNode links an (already detached) child under parent before ref (NoNode = append).
func linkNode(doc *dom.Document, parent, child, ref dom.NodeID) {
	c := &doc.Nodes[child]
	c.Parent = parent
	if ref == dom.NoNode {
		last := doc.Nodes[parent].LastChild
		c.PrevSibling = last
		c.NextSibling = dom.NoNode
		if last != dom.NoNode {
			doc.Nodes[last].NextSibling = child
		} else {
			doc.Nodes[parent].FirstChild = child
		}
		doc.Nodes[parent].LastChild = child
		return
	}
	prev := doc.Nodes[ref].PrevSibling
	c.PrevSibling = prev
	c.NextSibling = ref
	doc.Nodes[ref].PrevSibling = child
	if prev != dom.NoNode {
		doc.Nodes[prev].NextSibling = child
	} else {
		doc.Nodes[parent].FirstChild = child
	}
}

func childIDs(doc *dom.Document, id dom.NodeID) []dom.NodeID {
	var out []dom.NodeID
	for c := doc.Nodes[id].FirstChild; c != dom.NoNode; c = doc.Nodes[c].NextSibling {
		out = append(out, c)
	}
	return out
}

func countSubtree(doc *dom.Document, id dom.NodeID) int {
	n := 0
	var rec func(x dom.NodeID)
	rec = func(x dom.NodeID) {
		n++
		for c := doc.Nodes[x].FirstChild; c != dom.NoNode; c = doc.Nodes[c].NextSibling {
			rec(c)
		}
	}
	rec(id)
	return n
}

// cloneInto copies the subtree rooted at sid in src into dst as a detached
// subtree. Node cap must be checked by the caller.
func cloneInto(dst, src *dom.Document, sid dom.NodeID, deep bool, frags map[dom.NodeID]bool) dom.NodeID {
	sn := src.Nodes[sid]
	var nid dom.NodeID
	switch sn.Type {
	case dom.ElementNode:
		nid = dst.NewElement(sn.Tag, sn.CustomTag)
		for _, a := range sn.Attrs {
			prev, had := dst.IDIndex[a.Value]
			dst.SetAttribute(nid, a.Name, a.Value)
			if a.Name == "id" && a.Value != "" {
				if had {
					dst.IDIndex[a.Value] = prev
				} else {
					delete(dst.IDIndex, a.Value)
				}
			}
		}
		if frags != nil && src == dst && frags[sid] {
			frags[nid] = true
		}
	case dom.TextNode:
		nid = dst.NewText(sn.Data)
	case dom.CommentNode:
		nid = dst.NewComment(sn.Data)
	case dom.DoctypeNode:
		nid = dst.NewDoctype(sn.Data)
	default:
		nid = dst.NewElement(dom.TagUnknown, "div")
	}
	if deep {
		for c := src.Nodes[sid].FirstChild; c != dom.NoNode; c = src.Nodes[c].NextSibling {
			cid := cloneInto(dst, src, c, true, frags)
			linkNode(dst, nid, cid, dom.NoNode)
		}
	}
	return nid
}

func lowerTag(doc *dom.Document, id dom.NodeID) string { return doc.TagName(id) }

// ---------------------------------------------------------------------------
// serialization (with escaping)
// ---------------------------------------------------------------------------

var htmlTextEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
var htmlAttrEscaper = strings.NewReplacer("&", "&amp;", "\"", "&quot;")

func (st *bridgeState) serialize(id dom.NodeID, sb *strings.Builder, selfToo bool) {
	doc := st.r.doc
	n := &doc.Nodes[id]
	switch n.Type {
	case dom.DocumentNode:
		for _, c := range childIDs(doc, id) {
			st.serialize(c, sb, true)
		}
	case dom.DoctypeNode:
		sb.WriteString("<!DOCTYPE ")
		if n.Data != "" {
			sb.WriteString(n.Data)
		} else {
			sb.WriteString("html")
		}
		sb.WriteByte('>')
	case dom.CommentNode:
		sb.WriteString("<!--" + n.Data + "-->")
	case dom.TextNode:
		p := n.Parent
		if p != dom.NoNode && doc.Nodes[p].Type == dom.ElementNode {
			switch doc.Nodes[p].Tag {
			case dom.TagScript, dom.TagStyle:
				sb.WriteString(n.Data)
				return
			}
		}
		sb.WriteString(htmlTextEscaper.Replace(n.Data))
	case dom.ElementNode:
		if st.r.fragments[id] {
			for _, c := range childIDs(doc, id) {
				st.serialize(c, sb, true)
			}
			return
		}
		tag := doc.TagName(id)
		if selfToo {
			sb.WriteByte('<')
			sb.WriteString(tag)
			for _, a := range n.Attrs {
				sb.WriteByte(' ')
				sb.WriteString(a.Name)
				sb.WriteString(`="`)
				sb.WriteString(htmlAttrEscaper.Replace(a.Value))
				sb.WriteByte('"')
			}
			sb.WriteByte('>')
			if dom.IsVoidTag(n.Tag) {
				return
			}
		}
		for _, c := range childIDs(doc, id) {
			st.serialize(c, sb, true)
		}
		if selfToo {
			sb.WriteString("</" + tag + ">")
		}
	}
}

func (st *bridgeState) innerHTML(id dom.NodeID) string {
	var sb strings.Builder
	st.serialize(id, &sb, false)
	return sb.String()
}

func (st *bridgeState) outerHTML(id dom.NodeID) string {
	var sb strings.Builder
	st.serialize(id, &sb, true)
	return sb.String()
}

// ---------------------------------------------------------------------------
// node classification & wrapping
// ---------------------------------------------------------------------------

func (st *bridgeState) isFragment(id dom.NodeID) bool { return st.r.fragments[id] }

func (st *bridgeState) nodeType(id dom.NodeID) int {
	switch st.r.doc.Nodes[id].Type {
	case dom.DocumentNode:
		return 9
	case dom.ElementNode:
		if st.isFragment(id) {
			return 11
		}
		return 1
	case dom.TextNode:
		return 3
	case dom.CommentNode:
		return 8
	case dom.DoctypeNode:
		return 10
	}
	return 1
}

func (st *bridgeState) isElement(id dom.NodeID) bool { return st.nodeType(id) == 1 }

func (st *bridgeState) nodeName(id dom.NodeID) string {
	switch st.nodeType(id) {
	case 1:
		return strings.ToUpper(st.r.doc.TagName(id))
	case 3:
		return "#text"
	case 8:
		return "#comment"
	case 9:
		return "#document"
	case 10:
		return st.r.doc.Nodes[id].Data
	case 11:
		return "#document-fragment"
	}
	return ""
}

func (st *bridgeState) wrap(id dom.NodeID) goja.Value {
	if id == dom.NoNode || id < 0 || int(id) >= len(st.r.doc.Nodes) {
		return goja.Null()
	}
	return st.wrapObj(id)
}

func (st *bridgeState) wrapObj(id dom.NodeID) *goja.Object {
	r := st.r
	if id == r.doc.Root {
		return r.documentObj
	}
	if o, ok := r.nodeCache[id]; ok {
		return o
	}
	var proto *goja.Object
	switch st.nodeType(id) {
	case 1:
		proto = st.tagProtos[r.doc.TagName(id)]
		if proto == nil {
			proto = st.elemProto
		}
	case 3:
		proto = st.textProto
	case 8:
		proto = st.commentProto
	case 10:
		proto = st.doctypeProto
	case 11:
		proto = st.fragProto
	default:
		proto = st.nodeProto
	}
	o := st.vm.CreateObject(proto)
	r.nodeCache[id] = o
	st.ids[o] = id
	return o
}

func (st *bridgeState) idOfValue(v goja.Value) (dom.NodeID, bool) {
	o, ok := v.(*goja.Object)
	if !ok || o == nil {
		return dom.NoNode, false
	}
	id, ok := st.ids[o]
	return id, ok
}

func (st *bridgeState) this(call goja.FunctionCall) dom.NodeID {
	id, ok := st.idOfValue(call.This)
	if !ok {
		panic(st.vm.NewTypeError("Illegal invocation"))
	}
	return id
}

func (st *bridgeState) argNode(call goja.FunctionCall, i int) dom.NodeID {
	id, ok := st.idOfValue(call.Argument(i))
	if !ok {
		panic(st.vm.NewTypeError("Argument is not a Node"))
	}
	return id
}

func (st *bridgeState) nodeList(ids []dom.NodeID) *goja.Object {
	items := make([]interface{}, len(ids))
	for i, id := range ids {
		items[i] = st.wrap(id)
	}
	arr := st.vm.NewArray(items...)
	defMethod(st.vm, arr, "item", func(call goja.FunctionCall) goja.Value {
		i := int(call.Argument(0).ToInteger())
		if i < 0 || i >= len(ids) {
			return goja.Null()
		}
		return st.wrap(ids[i])
	})
	return arr
}

func keyOf(doc *dom.Document, id dom.NodeID) eventTargetKey {
	if id == doc.Root {
		return targetDocument
	}
	return eventTargetKey(id)
}

// ---------------------------------------------------------------------------
// mutation primitives
// ---------------------------------------------------------------------------

func (st *bridgeState) alloc(n int) {
	if !st.r.canAllocNodes(n) {
		st.r.throwDOMQuota()
	}
}

func (st *bridgeState) setAttr(id dom.NodeID, name, val string) {
	doc := st.r.doc
	lname := strings.ToLower(name)
	if lname == "id" && !isConnected(doc, id) {
		prev, had := doc.IDIndex[val]
		doc.SetAttribute(id, name, val)
		if val != "" {
			if had && prev != id {
				doc.IDIndex[val] = prev
			} else if cur, ok := doc.IDIndex[val]; ok && cur == id {
				delete(doc.IDIndex, val)
			}
		}
	} else {
		doc.SetAttribute(id, name, val)
	}
	st.r.markMutated()
}

func (st *bridgeState) removeAttr(id dom.NodeID, name string) {
	st.r.doc.RemoveAttribute(id, name)
	st.r.markMutated()
}

// insert places child under parent before ref (NoNode = append), handling
// fragments, cycles and id re-indexing.
func (st *bridgeState) insert(parent, child, ref dom.NodeID) {
	doc := st.r.doc
	pt := st.nodeType(parent)
	if pt != 1 && pt != 9 && pt != 11 {
		throwNamed(st.vm, "HierarchyRequestError", "The new child element cannot be inserted into this node type")
	}
	ct := st.nodeType(child)
	if ct == 9 {
		throwNamed(st.vm, "HierarchyRequestError", "Cannot insert a Document node")
	}
	if isInclusiveAncestor(doc, child, parent) {
		throwNamed(st.vm, "HierarchyRequestError", "The new child element contains the parent")
	}
	if ref != dom.NoNode && doc.Nodes[ref].Parent != parent {
		throwNamed(st.vm, "NotFoundError", "The node before which the new node is to be inserted is not a child of this node")
	}
	if ct == 11 {
		for _, k := range childIDs(doc, child) {
			st.insert(parent, k, ref)
		}
		return
	}
	if ref == child {
		ref = doc.Nodes[child].NextSibling
	}
	detachNode(doc, child)
	linkNode(doc, parent, child, ref)
	if isConnected(doc, parent) {
		indexSubtree(doc, child)
	}
	st.r.markMutated()
}

func (st *bridgeState) removeAllChildren(id dom.NodeID) {
	for _, c := range childIDs(st.r.doc, id) {
		detachNode(st.r.doc, c)
	}
}

func (st *bridgeState) setTextContent(id dom.NodeID, text string) {
	doc := st.r.doc
	switch st.nodeType(id) {
	case 3, 8:
		doc.Nodes[id].Data = text
	case 1, 11:
		st.removeAllChildren(id)
		if text != "" {
			st.alloc(1)
			linkNode(doc, id, doc.NewText(text), dom.NoNode)
			if isConnected(doc, id) {
				// text nodes carry no ids
			}
		}
	default:
		return
	}
	st.r.markMutated()
}

// parseFragmentInto parses markup and returns detached clones (in r.doc) of the
// fragment's top-level nodes, enforcing the node cap.
func (st *bridgeState) parseFragment(markup string) []dom.NodeID {
	fd := html.ParseString("<body>" + markup + "</body>")
	if fd == nil || !fd.Valid(fd.Body) {
		return nil
	}
	kids := childIDs(fd, fd.Body)
	total := 0
	for _, k := range kids {
		total += countSubtree(fd, k)
	}
	st.alloc(total)
	out := make([]dom.NodeID, 0, len(kids))
	for _, k := range kids {
		out = append(out, cloneInto(st.r.doc, fd, k, true, nil))
	}
	return out
}

func (st *bridgeState) setInnerHTML(id dom.NodeID, markup string) {
	kids := st.parseFragment(markup)
	st.removeAllChildren(id)
	doc := st.r.doc
	conn := isConnected(doc, id)
	for _, k := range kids {
		linkNode(doc, id, k, dom.NoNode)
		if conn {
			indexSubtree(doc, k)
		}
	}
	st.r.markMutated()
}

// argsToNodes converts ChildNode/ParentNode mixin arguments (Nodes or strings).
func (st *bridgeState) argsToNodes(args []goja.Value) []dom.NodeID {
	out := make([]dom.NodeID, 0, len(args))
	for _, a := range args {
		if id, ok := st.idOfValue(a); ok {
			out = append(out, id)
			continue
		}
		st.alloc(1)
		out = append(out, st.r.doc.NewText(a.String()))
	}
	return out
}

func (st *bridgeState) insertMany(parent dom.NodeID, nodes []dom.NodeID, ref dom.NodeID) {
	for _, n := range nodes {
		st.insert(parent, n, ref)
	}
}

// ---------------------------------------------------------------------------
// attribute reflection helpers
// ---------------------------------------------------------------------------

func (st *bridgeState) resolveURLAttr(raw string) string {
	if raw == "" {
		return ""
	}
	ref, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || ref.Scheme != "" {
		return raw
	}
	base := st.r.effectiveBaseURL()
	if base == nil {
		return raw
	}
	return base.ResolveReference(ref).String()
}

func (st *bridgeState) elemAttrOrNull(id dom.NodeID, name string) goja.Value {
	if v, ok := st.r.doc.GetAttribute(id, name); ok {
		return st.vm.ToValue(v)
	}
	return goja.Null()
}

func camelToKebab(s string) string {
	var sb strings.Builder
	for _, c := range s {
		if c >= 'A' && c <= 'Z' {
			sb.WriteByte('-')
			sb.WriteRune(c + 32)
		} else {
			sb.WriteRune(c)
		}
	}
	return sb.String()
}

func kebabToCamel(s string) string {
	var sb strings.Builder
	up := false
	for _, c := range s {
		if c == '-' {
			up = true
			continue
		}
		if up && c >= 'a' && c <= 'z' {
			sb.WriteRune(c - 32)
		} else {
			sb.WriteRune(c)
		}
		up = false
	}
	return sb.String()
}

// ---------------------------------------------------------------------------
// style attribute handling
// ---------------------------------------------------------------------------

type styleDecl struct {
	name, value string
	important   bool
}

func splitTopLevel(s string, sep byte) []string {
	var out []string
	depth := 0
	var quote byte
	start := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case quote != 0:
			if c == '\\' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '(':
			depth++
		case c == ')':
			if depth > 0 {
				depth--
			}
		case c == sep && depth == 0:
			out = append(out, s[start:i])
			start = i + 1
		}
	}
	return append(out, s[start:])
}

func parseStyleAttr(s string) []styleDecl {
	var out []styleDecl
	for _, part := range splitTopLevel(s, ';') {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		i := strings.IndexByte(part, ':')
		if i <= 0 {
			continue
		}
		name := strings.TrimSpace(part[:i])
		if !strings.HasPrefix(name, "--") {
			name = strings.ToLower(name)
		}
		val := strings.TrimSpace(part[i+1:])
		imp := false
		if j := strings.LastIndexByte(val, '!'); j >= 0 && strings.EqualFold(strings.TrimSpace(val[j+1:]), "important") {
			imp = true
			val = strings.TrimSpace(val[:j])
		}
		replaced := false
		for k := range out {
			if out[k].name == name {
				out[k].value, out[k].important = val, imp
				replaced = true
			}
		}
		if !replaced {
			out = append(out, styleDecl{name, val, imp})
		}
	}
	return out
}

func serializeStyle(ds []styleDecl) string {
	var sb strings.Builder
	for i, d := range ds {
		if i > 0 {
			sb.WriteByte(' ')
		}
		sb.WriteString(d.name + ": " + d.value)
		if d.important {
			sb.WriteString(" !important")
		}
		sb.WriteByte(';')
	}
	return sb.String()
}

func cssPropName(key string) string {
	if strings.HasPrefix(key, "--") {
		return key
	}
	if key == "cssFloat" {
		return "float"
	}
	if strings.Contains(key, "-") {
		return strings.ToLower(key)
	}
	for _, p := range []string{"webkit", "moz", "ms"} {
		if strings.HasPrefix(key, p) && len(key) > len(p) && key[len(p)] >= 'A' && key[len(p)] <= 'Z' {
			key = "-" + key
			break
		}
	}
	return camelToKebab(key)
}

type styleHandler struct {
	st    *bridgeState
	id    dom.NodeID
	funcs map[string]goja.Value
}

func (h *styleHandler) decls() []styleDecl {
	return parseStyleAttr(h.st.r.doc.Attr(h.id, "style"))
}

func (h *styleHandler) write(ds []styleDecl) {
	if len(ds) == 0 {
		if h.st.r.doc.HasAttribute(h.id, "style") {
			h.st.setAttr(h.id, "style", "")
		}
		return
	}
	h.st.setAttr(h.id, "style", serializeStyle(ds))
}

func (h *styleHandler) get(name string) (styleDecl, bool) {
	for _, d := range h.decls() {
		if d.name == name {
			return d, true
		}
	}
	return styleDecl{}, false
}

func (h *styleHandler) setProp(name, val string, important bool) {
	ds := h.decls()
	val = strings.TrimSpace(val)
	found := -1
	for i := range ds {
		if ds[i].name == name {
			found = i
		}
	}
	if val == "" {
		if found >= 0 {
			ds = append(ds[:found], ds[found+1:]...)
			h.write(ds)
		}
		return
	}
	if found >= 0 {
		ds[found].value, ds[found].important = val, important
	} else {
		ds = append(ds, styleDecl{name, val, important})
	}
	h.write(ds)
}

func (h *styleHandler) removeProp(name string) string {
	d, ok := h.get(name)
	if ok {
		h.setProp(name, "", false)
	}
	return d.value
}

func (h *styleHandler) Get(key string) goja.Value {
	vm := h.st.vm
	switch key {
	case "cssText":
		return vm.ToValue(serializeStyle(h.decls()))
	case "length":
		return vm.ToValue(len(h.decls()))
	case "getPropertyValue", "setProperty", "removeProperty", "getPropertyPriority", "item":
		if f, ok := h.funcs[key]; ok {
			return f
		}
		var fn func(call goja.FunctionCall) goja.Value
		switch key {
		case "getPropertyValue":
			fn = func(call goja.FunctionCall) goja.Value {
				d, _ := h.get(cssPropName(argStr(call, 0)))
				return vm.ToValue(d.value)
			}
		case "getPropertyPriority":
			fn = func(call goja.FunctionCall) goja.Value {
				if d, ok := h.get(cssPropName(argStr(call, 0))); ok && d.important {
					return vm.ToValue("important")
				}
				return vm.ToValue("")
			}
		case "setProperty":
			fn = func(call goja.FunctionCall) goja.Value {
				v := ""
				if !isNullish(call.Argument(1)) {
					v = call.Argument(1).String()
				}
				h.setProp(cssPropName(argStr(call, 0)), v, strings.EqualFold(call.Argument(2).String(), "important"))
				return goja.Undefined()
			}
		case "removeProperty":
			fn = func(call goja.FunctionCall) goja.Value {
				return vm.ToValue(h.removeProp(cssPropName(argStr(call, 0))))
			}
		case "item":
			fn = func(call goja.FunctionCall) goja.Value {
				ds := h.decls()
				i := int(call.Argument(0).ToInteger())
				if i < 0 || i >= len(ds) {
					return vm.ToValue("")
				}
				return vm.ToValue(ds[i].name)
			}
		}
		v := vm.ToValue(fn)
		h.funcs[key] = v
		return v
	}
	if key == "" {
		return nil
	}
	if key[0] >= '0' && key[0] <= '9' {
		ds := h.decls()
		if i, err := strconv.Atoi(key); err == nil && i >= 0 && i < len(ds) {
			return vm.ToValue(ds[i].name)
		}
		return nil
	}
	if d, ok := h.get(cssPropName(key)); ok {
		v := d.value
		return vm.ToValue(v)
	}
	// Do not shadow Object.prototype members (toString, constructor, ...).
	if op := vm.GlobalObject().Get("Object"); op != nil {
		if po, ok := op.(*goja.Object); ok {
			if p := po.Get("prototype"); p != nil {
				if pobj, ok := p.(*goja.Object); ok && pobj.Get(key) != nil && !goja.IsUndefined(pobj.Get(key)) {
					return nil
				}
			}
		}
	}
	if key == "then" || key == "toJSON" {
		return nil
	}
	return vm.ToValue("")
}

func (h *styleHandler) Set(key string, val goja.Value) bool {
	if key == "cssText" {
		h.st.setAttr(h.id, "style", val.String())
		return true
	}
	switch key {
	case "length", "getPropertyValue", "setProperty", "removeProperty", "getPropertyPriority", "item":
		return false
	}
	v := ""
	if !isNullish(val) {
		v = val.String()
	}
	imp := false
	if j := strings.LastIndexByte(v, '!'); j >= 0 && strings.EqualFold(strings.TrimSpace(v[j+1:]), "important") {
		imp, v = true, v[:j]
	}
	h.setProp(cssPropName(key), v, imp)
	return true
}

func (h *styleHandler) Has(key string) bool {
	switch key {
	case "cssText", "length", "getPropertyValue", "setProperty", "removeProperty", "getPropertyPriority", "item":
		return true
	}
	_, ok := h.get(cssPropName(key))
	return ok
}

func (h *styleHandler) Delete(key string) bool {
	h.removeProp(cssPropName(key))
	return true
}

func (h *styleHandler) Keys() []string {
	ds := h.decls()
	out := make([]string, len(ds))
	for i, d := range ds {
		out[i] = d.name
	}
	return out
}

type datasetHandler struct {
	st *bridgeState
	id dom.NodeID
}

func (h *datasetHandler) Get(key string) goja.Value {
	if v, ok := h.st.r.doc.GetAttribute(h.id, "data-"+camelToKebab(key)); ok {
		return h.st.vm.ToValue(v)
	}
	return nil
}

func (h *datasetHandler) Set(key string, val goja.Value) bool {
	h.st.setAttr(h.id, "data-"+camelToKebab(key), val.String())
	return true
}

func (h *datasetHandler) Has(key string) bool {
	return h.st.r.doc.HasAttribute(h.id, "data-"+camelToKebab(key))
}

func (h *datasetHandler) Delete(key string) bool {
	h.st.removeAttr(h.id, "data-"+camelToKebab(key))
	return true
}

func (h *datasetHandler) Keys() []string {
	var out []string
	for _, a := range h.st.r.doc.Nodes[h.id].Attrs {
		if strings.HasPrefix(a.Name, "data-") {
			out = append(out, kebabToCamel(a.Name[5:]))
		}
	}
	return out
}

// ---------------------------------------------------------------------------
// classList
// ---------------------------------------------------------------------------

func (st *bridgeState) classTokens(id dom.NodeID) []string {
	return strings.Fields(st.r.doc.Attr(id, "class"))
}

func (st *bridgeState) writeClasses(id dom.NodeID, toks []string) {
	st.setAttr(id, "class", strings.Join(toks, " "))
}

func (st *bridgeState) classList(id dom.NodeID) *goja.Object {
	if o, ok := st.classLists[id]; ok {
		return o
	}
	vm := st.vm
	o := vm.NewObject()
	has := func(toks []string, t string) int {
		for i, x := range toks {
			if x == t {
				return i
			}
		}
		return -1
	}
	tokArg := func(call goja.FunctionCall, i int) string {
		t := argStr(call, i)
		if t == "" {
			throwNamed(vm, "SyntaxError", "The token provided must not be empty.")
		}
		if strings.ContainsAny(t, " \t\n\r\f") {
			throwNamed(vm, "InvalidCharacterError", "The token provided contains HTML space characters, which are not valid in tokens.")
		}
		return t
	}
	defMethod(vm, o, "add", func(call goja.FunctionCall) goja.Value {
		toks := st.classTokens(id)
		for i := range call.Arguments {
			if t := tokArg(call, i); has(toks, t) < 0 {
				toks = append(toks, t)
			}
		}
		st.writeClasses(id, toks)
		return goja.Undefined()
	})
	defMethod(vm, o, "remove", func(call goja.FunctionCall) goja.Value {
		toks := st.classTokens(id)
		for i := range call.Arguments {
			t := tokArg(call, i)
			if k := has(toks, t); k >= 0 {
				toks = append(toks[:k], toks[k+1:]...)
			}
		}
		st.writeClasses(id, toks)
		return goja.Undefined()
	})
	defMethod(vm, o, "toggle", func(call goja.FunctionCall) goja.Value {
		t := tokArg(call, 0)
		toks := st.classTokens(id)
		k := has(toks, t)
		force := call.Argument(1)
		want := k < 0
		if !isNullish(force) {
			want = force.ToBoolean()
		}
		if want && k < 0 {
			toks = append(toks, t)
			st.writeClasses(id, toks)
		} else if !want && k >= 0 {
			toks = append(toks[:k], toks[k+1:]...)
			st.writeClasses(id, toks)
		}
		return vm.ToValue(want)
	})
	defMethod(vm, o, "contains", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(has(st.classTokens(id), argStr(call, 0)) >= 0)
	})
	defMethod(vm, o, "replace", func(call goja.FunctionCall) goja.Value {
		toks := st.classTokens(id)
		old, nw := tokArg(call, 0), tokArg(call, 1)
		k := has(toks, old)
		if k < 0 {
			return vm.ToValue(false)
		}
		if has(toks, nw) >= 0 {
			toks = append(toks[:k], toks[k+1:]...)
		} else {
			toks[k] = nw
		}
		st.writeClasses(id, toks)
		return vm.ToValue(true)
	})
	defMethod(vm, o, "item", func(call goja.FunctionCall) goja.Value {
		toks := st.classTokens(id)
		i := int(call.Argument(0).ToInteger())
		if i < 0 || i >= len(toks) {
			return goja.Null()
		}
		return vm.ToValue(toks[i])
	})
	defMethod(vm, o, "forEach", func(call goja.FunctionCall) goja.Value {
		fn, ok := goja.AssertFunction(call.Argument(0))
		if !ok {
			panic(vm.NewTypeError("callback is not a function"))
		}
		for i, t := range st.classTokens(id) {
			if _, err := fn(call.Argument(1), vm.ToValue(t), vm.ToValue(i), o); err != nil {
				panic(err)
			}
		}
		return goja.Undefined()
	})
	defMethod(vm, o, "toString", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(st.r.doc.Attr(id, "class"))
	})
	defAccessor(vm, o, "length", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(len(st.classTokens(id)))
	}, nil)
	defAccessor(vm, o, "value", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(st.r.doc.Attr(id, "class"))
	}, func(call goja.FunctionCall) goja.Value {
		st.setAttr(id, "class", argStr(call, 0))
		return goja.Undefined()
	})
	st.classLists[id] = o
	return o
}

// ---------------------------------------------------------------------------
// events
// ---------------------------------------------------------------------------

var (
	symEventProto     = goja.NewSymbol("cobalt.eventProto")
	symImmediateStop  = goja.NewSymbol("cobalt.stopImmediate")
	symEventDispatchd = goja.NewSymbol("cobalt.dispatching")
)

type pathEntry struct {
	key  eventTargetKey
	obj  *goja.Object
	node dom.NodeID // NoNode for window/document
}

func parseListenerOpts(v goja.Value) (once, capture bool) {
	if isNullish(v) {
		return
	}
	if o, ok := v.(*goja.Object); ok {
		if x := o.Get("once"); x != nil {
			once = x.ToBoolean()
		}
		if x := o.Get("capture"); x != nil {
			capture = x.ToBoolean()
		}
		return
	}
	capture = v.ToBoolean()
	return
}

func addListenerImpl(r *pageRuntime, key eventTargetKey, call goja.FunctionCall) {
	typ := call.Argument(0).String()
	fnVal := call.Argument(1)
	if isNullish(fnVal) {
		return
	}
	fn, _ := goja.AssertFunction(fnVal)
	if fn == nil {
		o, ok := fnVal.(*goja.Object)
		if !ok {
			return
		}
		if _, ok := goja.AssertFunction(o.Get("handleEvent")); !ok {
			return
		}
	}
	once, capture := parseListenerOpts(call.Argument(2))
	m := r.listeners[key]
	if m == nil {
		m = make(map[string][]*eventListenerEntry)
		r.listeners[key] = m
	}
	for _, e := range m[typ] {
		if e.fnVal.SameAs(fnVal) && e.capture == capture {
			return
		}
	}
	total := 0
	for _, l := range m {
		total += len(l)
	}
	if total >= 4096 {
		return
	}
	m[typ] = append(m[typ], &eventListenerEntry{fn: fn, fnVal: fnVal, once: once, capture: capture})
}

func removeListenerImpl(r *pageRuntime, key eventTargetKey, call goja.FunctionCall) {
	typ := call.Argument(0).String()
	fnVal := call.Argument(1)
	_, capture := parseListenerOpts(call.Argument(2))
	m := r.listeners[key]
	if m == nil {
		return
	}
	list := m[typ]
	for i, e := range list {
		if e.fnVal.SameAs(fnVal) && e.capture == capture {
			nl := make([]*eventListenerEntry, 0, len(list)-1)
			nl = append(nl, list[:i]...)
			nl = append(nl, list[i+1:]...)
			m[typ] = nl
			return
		}
	}
}

func listenerPresent(list []*eventListenerEntry, e *eventListenerEntry) bool {
	for _, x := range list {
		if x == e {
			return true
		}
	}
	return false
}

// runCallback invokes f(this, ev) either directly (inside a running script) or
// via the sandbox guard (when initiated from Go).
func runCallback(r *pageRuntime, guard bool, label string, f func() (goja.Value, error)) goja.Value {
	var v goja.Value
	var err error
	if guard {
		v, err = r.execGuarded(label, f)
	} else {
		v, err = f()
	}
	if err != nil {
		r.recordError(label + ": " + err.Error())
		return nil
	}
	return v
}

func (r *pageRuntime) inlineHandler(code string) goja.Callable {
	v, err := r.vm.RunString("(function(event){" + code + "\n})")
	if err != nil {
		r.recordError("inline handler: " + err.Error())
		return nil
	}
	fn, _ := goja.AssertFunction(v)
	return fn
}

func eventFlag(ev *goja.Object, name string) bool {
	v := ev.Get(name)
	return v != nil && !goja.IsUndefined(v) && v.ToBoolean()
}

func immediateStopped(ev *goja.Object) bool {
	v := ev.GetSymbol(symImmediateStop)
	return v != nil && !goja.IsUndefined(v) && v.ToBoolean()
}

// invokePath runs handlers/listeners for one path entry. phase: 0 capture,
// 1 at-target, 2 bubble.
func invokePath(r *pageRuntime, pe pathEntry, ev *goja.Object, typ string, phase int, guard bool) {
	vm := r.vm
	_ = ev.Set("currentTarget", pe.obj)
	_ = ev.Set("eventPhase", phase+1)
	if phase != 0 {
		var h goja.Callable
		if hv := pe.obj.Get("on" + typ); hv != nil {
			h, _ = goja.AssertFunction(hv)
		}
		if h == nil && pe.node != dom.NoNode && r.doc.Valid(pe.node) {
			if code, ok := r.doc.GetAttribute(pe.node, "on"+typ); ok && code != "" {
				h = r.inlineHandler(code)
			}
		}
		if h != nil {
			res := runCallback(r, guard, "on"+typ, func() (goja.Value, error) {
				return h(pe.obj, ev)
			})
			if res != nil && res.ExportType() != nil && res.ExportType().Kind().String() == "bool" && !res.ToBoolean() {
				if eventFlag(ev, "cancelable") {
					_ = ev.Set("defaultPrevented", true)
					_ = ev.Set("returnValue", false)
				}
			}
		}
	}
	list := append([]*eventListenerEntry(nil), r.listeners[pe.key][typ]...)
	for _, e := range list {
		if immediateStopped(ev) {
			return
		}
		if phase == 0 && !e.capture {
			continue
		}
		if phase == 2 && e.capture {
			continue
		}
		if !listenerPresent(r.listeners[pe.key][typ], e) {
			continue
		}
		if e.once {
			cur := r.listeners[pe.key][typ]
			nl := make([]*eventListenerEntry, 0, len(cur))
			for _, x := range cur {
				if x != e {
					nl = append(nl, x)
				}
			}
			r.listeners[pe.key][typ] = nl
		}
		fn := e.fn
		this := goja.Value(pe.obj)
		if fn == nil {
			o, _ := e.fnVal.(*goja.Object)
			if o == nil {
				continue
			}
			fn, _ = goja.AssertFunction(o.Get("handleEvent"))
			this = o
			if fn == nil {
				continue
			}
		}
		runCallback(r, guard, "event "+typ, func() (goja.Value, error) {
			return fn(this, ev)
		})
		if r.budgetExhausted {
			return
		}
	}
	_ = vm
}

// dispatchEventCore dispatches ev along path (path[0] is the target).
// Returns true if the event was NOT default-prevented.
func dispatchEventCore(r *pageRuntime, path []pathEntry, ev *goja.Object, guard bool) bool {
	if len(path) == 0 {
		return true
	}
	typ := ""
	if tv := ev.Get("type"); tv != nil && !goja.IsUndefined(tv) {
		typ = tv.String()
	}
	bubbles := eventFlag(ev, "bubbles")
	_ = ev.Set("target", path[0].obj)
	_ = ev.Set("srcElement", path[0].obj)
	_ = ev.Set("cancelBubble", false)
	_ = ev.DefineDataPropertySymbol(symImmediateStop, r.vm.ToValue(false), goja.FLAG_TRUE, goja.FLAG_TRUE, goja.FLAG_FALSE)
	for i := len(path) - 1; i >= 1; i-- {
		if eventFlag(ev, "cancelBubble") || immediateStopped(ev) {
			break
		}
		invokePath(r, path[i], ev, typ, 0, guard)
	}
	if !eventFlag(ev, "cancelBubble") && !immediateStopped(ev) {
		invokePath(r, path[0], ev, typ, 1, guard)
	}
	if bubbles {
		for i := 1; i < len(path); i++ {
			if eventFlag(ev, "cancelBubble") || immediateStopped(ev) {
				break
			}
			invokePath(r, path[i], ev, typ, 2, guard)
		}
	}
	_ = ev.Set("currentTarget", goja.Null())
	_ = ev.Set("eventPhase", 0)
	return !eventFlag(ev, "defaultPrevented")
}

func (st *bridgeState) buildPath(id dom.NodeID) []pathEntry {
	r := st.r
	doc := r.doc
	path := []pathEntry{}
	if id == doc.Root {
		path = append(path, pathEntry{targetDocument, r.documentObj, dom.NoNode})
		path = append(path, pathEntry{targetWindow, r.vm.GlobalObject(), dom.NoNode})
		return path
	}
	path = append(path, pathEntry{eventTargetKey(id), st.wrapObj(id), id})
	cur := doc.Nodes[id].Parent
	for n := 0; cur != dom.NoNode && n < 1<<16; n++ {
		if cur == doc.Root {
			path = append(path, pathEntry{targetDocument, r.documentObj, dom.NoNode})
			path = append(path, pathEntry{targetWindow, r.vm.GlobalObject(), dom.NoNode})
			break
		}
		path = append(path, pathEntry{eventTargetKey(cur), st.wrapObj(cur), cur})
		cur = doc.Nodes[cur].Parent
	}
	return path
}

func (st *bridgeState) dispatchOn(id dom.NodeID, evv goja.Value) bool {
	ev, ok := evv.(*goja.Object)
	if !ok || ev == nil {
		panic(st.vm.NewTypeError("Argument 1 is not an Event"))
	}
	if tv := ev.Get("type"); tv == nil || goja.IsUndefined(tv) {
		panic(st.vm.NewTypeError("Argument 1 is not an Event"))
	}
	return dispatchEventCore(st.r, st.buildPath(id), ev, false)
}

// newGoEvent builds a trusted Event object from Go.
func newGoEvent(r *pageRuntime, typ string, bubbles, cancelable bool) *goja.Object {
	vm := r.vm
	var proto *goja.Object
	if pv := vm.GlobalObject().GetSymbol(symEventProto); pv != nil {
		proto, _ = pv.(*goja.Object)
	}
	var ev *goja.Object
	if proto != nil {
		ev = vm.CreateObject(proto)
	} else {
		ev = vm.NewObject()
	}
	initEventProps(r, ev, typ, bubbles, cancelable, false)
	_ = ev.Set("isTrusted", true)
	return ev
}

func dispatchDocEvent(r *pageRuntime, eventType string) {
	if r == nil || r.documentObj == nil {
		return
	}
	ev := newGoEvent(r, eventType, true, false)
	path := []pathEntry{
		{targetDocument, r.documentObj, dom.NoNode},
		{targetWindow, r.vm.GlobalObject(), dom.NoNode},
	}
	dispatchEventCore(r, path, ev, true)
}

// ---------------------------------------------------------------------------
// cookies
// ---------------------------------------------------------------------------

func (st *bridgeState) cookieString() string {
	r := st.r
	parts := make([]string, 0, len(r.cookieOrder))
	for _, k := range r.cookieOrder {
		parts = append(parts, k+"="+r.cookies[k])
	}
	return strings.Join(parts, "; ")
}

func (st *bridgeState) deleteCookie(name string) {
	r := st.r
	if _, ok := r.cookies[name]; !ok {
		return
	}
	delete(r.cookies, name)
	for i, k := range r.cookieOrder {
		if k == name {
			r.cookieOrder = append(r.cookieOrder[:i], r.cookieOrder[i+1:]...)
			break
		}
	}
}

func (st *bridgeState) setCookie(raw string) {
	r := st.r
	parts := strings.Split(raw, ";")
	nv := strings.TrimSpace(parts[0])
	eq := strings.IndexByte(nv, '=')
	if eq <= 0 {
		return
	}
	name := strings.TrimSpace(nv[:eq])
	val := strings.TrimSpace(nv[eq+1:])
	if name == "" || len(name)+len(val) > maxCookieBytes {
		return
	}
	expired := false
	for _, a := range parts[1:] {
		a = strings.TrimSpace(a)
		k, v := a, ""
		if i := strings.IndexByte(a, '='); i >= 0 {
			k, v = strings.TrimSpace(a[:i]), strings.TrimSpace(a[i+1:])
		}
		switch strings.ToLower(k) {
		case "httponly":
			return // JS may never create HttpOnly cookies
		case "secure":
			if r.parsedBase == nil || r.parsedBase.Scheme != "https" {
				return
			}
		case "max-age":
			if n, err := strconv.Atoi(v); err == nil && n <= 0 {
				expired = true
			}
		case "expires":
			if t, err := http.ParseTime(v); err == nil && t.Before(time.Now()) {
				expired = true
			}
		}
	}
	if expired {
		st.deleteCookie(name)
		return
	}
	if _, ok := r.cookies[name]; !ok {
		if len(r.cookieOrder) >= maxCookies {
			return
		}
		r.cookieOrder = append(r.cookieOrder, name)
	}
	r.cookies[name] = val
}

// ---------------------------------------------------------------------------
// install
// ---------------------------------------------------------------------------

var reflectedStringAttrs = []struct{ prop, attr string }{
	{"title", "title"}, {"alt", "alt"}, {"placeholder", "placeholder"}, {"role", "role"},
	{"name", "name"}, {"lang", "lang"}, {"dir", "dir"}, {"rel", "rel"}, {"target", "target"},
	{"htmlFor", "for"}, {"content", "content"}, {"charset", "charset"}, {"autocomplete", "autocomplete"},
	{"accept", "accept"}, {"download", "download"}, {"crossOrigin", "crossorigin"}, {"media", "media"},
	{"integrity", "integrity"}, {"srcset", "srcset"}, {"sizes", "sizes"}, {"loading", "loading"},
	{"method", "method"}, {"pattern", "pattern"}, {"accessKey", "accesskey"}, {"slot", "slot"},
}

var reflectedBoolAttrs = []string{
	"disabled", "checked", "hidden", "selected", "readOnly", "required", "multiple",
	"autofocus", "async", "defer", "open", "noValidate", "draggable",
}

var tagProtoNames = map[string]string{
	"a": "HTMLAnchorElement", "div": "HTMLDivElement", "span": "HTMLSpanElement", "p": "HTMLParagraphElement",
	"img": "HTMLImageElement", "input": "HTMLInputElement", "button": "HTMLButtonElement", "form": "HTMLFormElement",
	"script": "HTMLScriptElement", "style": "HTMLStyleElement", "link": "HTMLLinkElement", "body": "HTMLBodyElement",
	"head": "HTMLHeadElement", "html": "HTMLHtmlElement", "select": "HTMLSelectElement", "option": "HTMLOptionElement",
	"textarea": "HTMLTextAreaElement", "table": "HTMLTableElement", "ul": "HTMLUListElement", "ol": "HTMLOListElement",
	"li": "HTMLLIElement", "canvas": "HTMLCanvasElement", "video": "HTMLVideoElement", "audio": "HTMLAudioElement",
	"iframe": "HTMLIFrameElement", "label": "HTMLLabelElement", "meta": "HTMLMetaElement", "title": "HTMLTitleElement",
	"br": "HTMLBRElement", "hr": "HTMLHRElement", "h1": "HTMLHeadingElement", "h2": "HTMLHeadingElement",
	"h3": "HTMLHeadingElement", "h4": "HTMLHeadingElement", "h5": "HTMLHeadingElement", "h6": "HTMLHeadingElement",
	"pre": "HTMLPreElement", "template": "HTMLTemplateElement", "tr": "HTMLTableRowElement",
	"td": "HTMLTableCellElement", "th": "HTMLTableCellElement",
}

func installDOMBridge(r *pageRuntime) {
	vm := r.vm
	st := &bridgeState{
		r: r, vm: vm,
		ids:        make(map[*goja.Object]dom.NodeID),
		tagProtos:  make(map[string]*goja.Object),
		classLists: make(map[dom.NodeID]*goja.Object),
		styles:     make(map[dom.NodeID]*goja.Object),
		datasets:   make(map[dom.NodeID]*goja.Object),
		active:     dom.NoNode,
	}
	global := vm.GlobalObject()

	// ---- constructors / prototypes ----
	mkCtor := func(name string, parent *goja.Object) (*goja.Object, *goja.Object) {
		ctor, proto := newCtor(vm, name, func(call goja.ConstructorCall) *goja.Object {
			panic(vm.NewTypeError("Illegal constructor"))
		})
		if parent != nil {
			_ = proto.SetPrototype(parent)
		}
		return ctor, proto
	}
	nodeCtor, nodeProto := mkCtor("Node", nil)
	defineNodeConstants(vm, nodeCtor)
	defineNodeConstants(vm, nodeProto)
	st.nodeProto = nodeProto
	_, st.elemProto = mkCtor("Element", nodeProto)
	htmlCtor, htmlProto := mkCtor("HTMLElement", st.elemProto)
	_ = htmlCtor
	st.elemProto = htmlProto // all wrapped elements behave as HTMLElement
	_, charProto := mkCtor("CharacterData", nodeProto)
	_, st.textProto = mkCtor("Text", charProto)
	_, st.commentProto = mkCtor("Comment", charProto)
	_, st.fragProto = mkCtor("DocumentFragment", nodeProto)
	_, st.doctypeProto = mkCtor("DocumentType", nodeProto)
	_, st.docProto = mkCtor("Document", nodeProto)
	protoByName := map[string]*goja.Object{}
	for tag, name := range tagProtoNames {
		p, ok := protoByName[name]
		if !ok {
			_, p = mkCtor(name, htmlProto)
			protoByName[name] = p
		}
		st.tagProtos[tag] = p
	}

	doc := r.doc
	r.documentObj = vm.CreateObject(st.docProto)
	st.ids[r.documentObj] = doc.Root

	st.installNodeProto()
	st.installElementProto()
	st.installDocument()
	st.installWindowExtras()

	_ = global.Set("document", r.documentObj)
}

func (st *bridgeState) installNodeProto() {
	vm, r, doc := st.vm, st.r, st.r.doc
	p := st.nodeProto

	ro := func(name string, f func(id dom.NodeID) goja.Value) {
		defAccessor(vm, p, name, func(call goja.FunctionCall) goja.Value { return f(st.this(call)) }, nil)
	}
	ro("nodeType", func(id dom.NodeID) goja.Value { return vm.ToValue(st.nodeType(id)) })
	ro("nodeName", func(id dom.NodeID) goja.Value { return vm.ToValue(st.nodeName(id)) })
	ro("ownerDocument", func(id dom.NodeID) goja.Value {
		if id == doc.Root {
			return goja.Null()
		}
		return r.documentObj
	})
	ro("isConnected", func(id dom.NodeID) goja.Value { return vm.ToValue(isConnected(doc, id)) })
	ro("baseURI", func(id dom.NodeID) goja.Value {
		if b := r.effectiveBaseURL(); b != nil {
			return vm.ToValue(b.String())
		}
		return vm.ToValue("about:blank")
	})

	defAccessor(vm, p, "nodeValue", func(call goja.FunctionCall) goja.Value {
		id := st.this(call)
		if t := st.nodeType(id); t == 3 || t == 8 {
			return vm.ToValue(doc.Nodes[id].Data)
		}
		return goja.Null()
	}, func(call goja.FunctionCall) goja.Value {
		id := st.this(call)
		if t := st.nodeType(id); t == 3 || t == 8 {
			v := ""
			if !isNullish(call.Argument(0)) {
				v = call.Argument(0).String()
			}
			doc.Nodes[id].Data = v
			r.markMutated()
		}
		return goja.Undefined()
	})
	for _, name := range []string{"data", "wholeText"} {
		defAccessor(vm, p, name, func(call goja.FunctionCall) goja.Value {
			id := st.this(call)
			if t := st.nodeType(id); t == 3 || t == 8 {
				return vm.ToValue(doc.Nodes[id].Data)
			}
			return goja.Undefined()
		}, func(call goja.FunctionCall) goja.Value {
			id := st.this(call)
			if t := st.nodeType(id); t == 3 || t == 8 {
				doc.Nodes[id].Data = argStr(call, 0)
				r.markMutated()
			}
			return goja.Undefined()
		})
	}
	defAccessor(vm, p, "length", func(call goja.FunctionCall) goja.Value {
		id := st.this(call)
		if t := st.nodeType(id); t == 3 || t == 8 {
			return vm.ToValue(len(doc.Nodes[id].Data))
		}
		return goja.Undefined()
	}, nil)
	defAccessor(vm, p, "textContent", func(call goja.FunctionCall) goja.Value {
		id := st.this(call)
		switch st.nodeType(id) {
		case 9, 10:
			return goja.Null()
		}
		return vm.ToValue(doc.TextContent(id))
	}, func(call goja.FunctionCall) goja.Value {
		v := ""
		if !isNullish(call.Argument(0)) {
			v = call.Argument(0).String()
		}
		st.setTextContent(st.this(call), v)
		return goja.Undefined()
	})

	// tree traversal
	ro("parentNode", func(id dom.NodeID) goja.Value {
		pa := doc.Nodes[id].Parent
		return st.wrap(pa)
	})
	ro("parentElement", func(id dom.NodeID) goja.Value {
		pa := doc.Nodes[id].Parent
		if pa == dom.NoNode || !st.isElement(pa) {
			return goja.Null()
		}
		return st.wrap(pa)
	})
	ro("firstChild", func(id dom.NodeID) goja.Value { return st.wrap(doc.Nodes[id].FirstChild) })
	ro("lastChild", func(id dom.NodeID) goja.Value { return st.wrap(doc.Nodes[id].LastChild) })
	ro("nextSibling", func(id dom.NodeID) goja.Value { return st.wrap(doc.Nodes[id].NextSibling) })
	ro("previousSibling", func(id dom.NodeID) goja.Value { return st.wrap(doc.Nodes[id].PrevSibling) })
	elemKids := func(id dom.NodeID) []dom.NodeID {
		var out []dom.NodeID
		for _, c := range childIDs(doc, id) {
			if st.isElement(c) {
				out = append(out, c)
			}
		}
		return out
	}
	ro("firstElementChild", func(id dom.NodeID) goja.Value {
		for c := doc.Nodes[id].FirstChild; c != dom.NoNode; c = doc.Nodes[c].NextSibling {
			if st.isElement(c) {
				return st.wrap(c)
			}
		}
		return goja.Null()
	})
	ro("lastElementChild", func(id dom.NodeID) goja.Value {
		for c := doc.Nodes[id].LastChild; c != dom.NoNode; c = doc.Nodes[c].PrevSibling {
			if st.isElement(c) {
				return st.wrap(c)
			}
		}
		return goja.Null()
	})
	ro("nextElementSibling", func(id dom.NodeID) goja.Value {
		for c := doc.Nodes[id].NextSibling; c != dom.NoNode; c = doc.Nodes[c].NextSibling {
			if st.isElement(c) {
				return st.wrap(c)
			}
		}
		return goja.Null()
	})
	ro("previousElementSibling", func(id dom.NodeID) goja.Value {
		for c := doc.Nodes[id].PrevSibling; c != dom.NoNode; c = doc.Nodes[c].PrevSibling {
			if st.isElement(c) {
				return st.wrap(c)
			}
		}
		return goja.Null()
	})
	ro("children", func(id dom.NodeID) goja.Value { return st.nodeList(elemKids(id)) })
	ro("childNodes", func(id dom.NodeID) goja.Value { return st.nodeList(childIDs(doc, id)) })
	ro("childElementCount", func(id dom.NodeID) goja.Value { return vm.ToValue(len(elemKids(id))) })

	defMethod(vm, p, "hasChildNodes", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(doc.Nodes[st.this(call)].FirstChild != dom.NoNode)
	})
	defMethod(vm, p, "contains", func(call goja.FunctionCall) goja.Value {
		id := st.this(call)
		o, ok := st.idOfValue(call.Argument(0))
		if !ok {
			return vm.ToValue(false)
		}
		return vm.ToValue(isInclusiveAncestor(doc, id, o))
	})
	defMethod(vm, p, "getRootNode", func(call goja.FunctionCall) goja.Value {
		cur := st.this(call)
		for doc.Nodes[cur].Parent != dom.NoNode {
			cur = doc.Nodes[cur].Parent
		}
		return st.wrap(cur)
	})
	defMethod(vm, p, "isSameNode", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(call.This.SameAs(call.Argument(0)))
	})
	defMethod(vm, p, "isEqualNode", func(call goja.FunctionCall) goja.Value {
		o, ok := st.idOfValue(call.Argument(0))
		if !ok {
			return vm.ToValue(false)
		}
		return vm.ToValue(st.outerHTML(st.this(call)) == st.outerHTML(o))
	})
	defMethod(vm, p, "normalize", func(call goja.FunctionCall) goja.Value { return goja.Undefined() })

	// manipulation
	defMethod(vm, p, "appendChild", func(call goja.FunctionCall) goja.Value {
		st.insert(st.this(call), st.argNode(call, 0), dom.NoNode)
		return call.Argument(0)
	})
	defMethod(vm, p, "insertBefore", func(call goja.FunctionCall) goja.Value {
		ref := dom.NoNode
		if !isNullish(call.Argument(1)) {
			ref = st.argNode(call, 1)
		}
		st.insert(st.this(call), st.argNode(call, 0), ref)
		return call.Argument(0)
	})
	defMethod(vm, p, "removeChild", func(call goja.FunctionCall) goja.Value {
		id, c := st.this(call), st.argNode(call, 0)
		if doc.Nodes[c].Parent != id {
			throwNamed(vm, "NotFoundError", "The node to be removed is not a child of this node")
		}
		detachNode(doc, c)
		r.markMutated()
		return call.Argument(0)
	})
	defMethod(vm, p, "replaceChild", func(call goja.FunctionCall) goja.Value {
		id, nw, old := st.this(call), st.argNode(call, 0), st.argNode(call, 1)
		if doc.Nodes[old].Parent != id {
			throwNamed(vm, "NotFoundError", "The node to be replaced is not a child of this node")
		}
		if nw != old {
			st.insert(id, nw, old)
			detachNode(doc, old)
		}
		return call.Argument(1)
	})
	defMethod(vm, p, "remove", func(call goja.FunctionCall) goja.Value {
		id := st.this(call)
		if doc.Nodes[id].Parent != dom.NoNode {
			detachNode(doc, id)
			r.markMutated()
		}
		return goja.Undefined()
	})
	defMethod(vm, p, "append", func(call goja.FunctionCall) goja.Value {
		id := st.this(call)
		st.insertMany(id, st.argsToNodes(call.Arguments), dom.NoNode)
		return goja.Undefined()
	})
	defMethod(vm, p, "prepend", func(call goja.FunctionCall) goja.Value {
		id := st.this(call)
		nodes := st.argsToNodes(call.Arguments)
		ref := doc.Nodes[id].FirstChild
		for ref != dom.NoNode && containsID(nodes, ref) {
			ref = doc.Nodes[ref].NextSibling
		}
		st.insertMany(id, nodes, ref)
		return goja.Undefined()
	})
	defMethod(vm, p, "before", func(call goja.FunctionCall) goja.Value {
		id := st.this(call)
		pa := doc.Nodes[id].Parent
		if pa == dom.NoNode {
			return goja.Undefined()
		}
		nodes := st.argsToNodes(call.Arguments)
		st.insertMany(pa, nodes, id)
		return goja.Undefined()
	})
	defMethod(vm, p, "after", func(call goja.FunctionCall) goja.Value {
		id := st.this(call)
		pa := doc.Nodes[id].Parent
		if pa == dom.NoNode {
			return goja.Undefined()
		}
		nodes := st.argsToNodes(call.Arguments)
		ref := doc.Nodes[id].NextSibling
		for ref != dom.NoNode && containsID(nodes, ref) {
			ref = doc.Nodes[ref].NextSibling
		}
		st.insertMany(pa, nodes, ref)
		return goja.Undefined()
	})
	defMethod(vm, p, "replaceWith", func(call goja.FunctionCall) goja.Value {
		id := st.this(call)
		pa := doc.Nodes[id].Parent
		if pa == dom.NoNode {
			return goja.Undefined()
		}
		nodes := st.argsToNodes(call.Arguments)
		ref := doc.Nodes[id].NextSibling
		for ref != dom.NoNode && containsID(nodes, ref) {
			ref = doc.Nodes[ref].NextSibling
		}
		if !containsID(nodes, id) {
			detachNode(doc, id)
		}
		st.insertMany(pa, nodes, ref)
		return goja.Undefined()
	})
	defMethod(vm, p, "cloneNode", func(call goja.FunctionCall) goja.Value {
		id := st.this(call)
		deep := call.Argument(0).ToBoolean()
		n := 1
		if deep {
			n = countSubtree(doc, id)
		}
		st.alloc(n)
		if id == doc.Root {
			panic(vm.NewTypeError("Cannot clone a Document"))
		}
		nid := cloneInto(doc, doc, id, deep, r.fragments)
		return st.wrap(nid)
	})

	// scoped queries
	defMethod(vm, p, "querySelector", func(call goja.FunctionCall) goja.Value {
		return st.wrap(doc.QuerySelector(st.this(call), argStr(call, 0)))
	})
	defMethod(vm, p, "querySelectorAll", func(call goja.FunctionCall) goja.Value {
		return st.nodeList(doc.QuerySelectorAll(st.this(call), argStr(call, 0)))
	})
	defMethod(vm, p, "getElementsByTagName", func(call goja.FunctionCall) goja.Value {
		return st.nodeList(st.byTag(st.this(call), argStr(call, 0)))
	})
	defMethod(vm, p, "getElementsByClassName", func(call goja.FunctionCall) goja.Value {
		return st.nodeList(st.byClass(st.this(call), argStr(call, 0)))
	})

	// events
	defMethod(vm, p, "addEventListener", func(call goja.FunctionCall) goja.Value {
		addListenerImpl(r, keyOf(doc, st.this(call)), call)
		return goja.Undefined()
	})
	defMethod(vm, p, "removeEventListener", func(call goja.FunctionCall) goja.Value {
		removeListenerImpl(r, keyOf(doc, st.this(call)), call)
		return goja.Undefined()
	})
	defMethod(vm, p, "dispatchEvent", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(st.dispatchOn(st.this(call), call.Argument(0)))
	})
}

func containsID(list []dom.NodeID, id dom.NodeID) bool {
	for _, x := range list {
		if x == id {
			return true
		}
	}
	return false
}

func (st *bridgeState) byTag(root dom.NodeID, tag string) []dom.NodeID {
	doc := st.r.doc
	tag = strings.ToLower(tag)
	var out []dom.NodeID
	doc.Walk(root, func(id dom.NodeID) bool {
		if id != root && st.isElement(id) && (tag == "*" || doc.TagName(id) == tag) {
			out = append(out, id)
		}
		return true
	})
	return out
}

func (st *bridgeState) byClass(root dom.NodeID, classes string) []dom.NodeID {
	doc := st.r.doc
	want := strings.Fields(classes)
	if len(want) == 0 {
		return nil
	}
	var out []dom.NodeID
	doc.Walk(root, func(id dom.NodeID) bool {
		if id == root || !st.isElement(id) {
			return true
		}
		for _, w := range want {
			if !doc.HasClass(id, w) {
				return true
			}
		}
		out = append(out, id)
		return true
	})
	return out
}

func (st *bridgeState) installElementProto() {
	vm, r, doc := st.vm, st.r, st.r.doc
	p := st.elemProto
	// Text/Comment/Fragment protos get a subset of node features automatically
	// through nodeProto; element-only API lives on elemProto.

	elem := func(call goja.FunctionCall) dom.NodeID { return st.this(call) }

	defAccessor(vm, p, "tagName", func(call goja.FunctionCall) goja.Value {
		id := elem(call)
		if st.nodeType(id) != 1 {
			return goja.Undefined()
		}
		return vm.ToValue(strings.ToUpper(doc.TagName(id)))
	}, nil)
	defAccessor(vm, p, "localName", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(doc.TagName(elem(call)))
	}, nil)
	defAccessor(vm, p, "namespaceURI", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue("http://www.w3.org/1999/xhtml")
	}, nil)
	strAttr := func(prop, attr string) {
		defAccessor(vm, p, prop, func(call goja.FunctionCall) goja.Value {
			return vm.ToValue(doc.Attr(elem(call), attr))
		}, func(call goja.FunctionCall) goja.Value {
			st.setAttr(elem(call), attr, argStr(call, 0))
			return goja.Undefined()
		})
	}
	strAttr("id", "id")
	strAttr("className", "class")
	for _, ra := range reflectedStringAttrs {
		strAttr(ra.prop, ra.attr)
	}
	for _, b := range reflectedBoolAttrs {
		attr := strings.ToLower(b)
		defAccessor(vm, p, b, func(call goja.FunctionCall) goja.Value {
			return vm.ToValue(doc.HasAttribute(elem(call), attr))
		}, func(call goja.FunctionCall) goja.Value {
			id := elem(call)
			if call.Argument(0).ToBoolean() {
				if !doc.HasAttribute(id, attr) {
					st.setAttr(id, attr, "")
				}
			} else if doc.HasAttribute(id, attr) {
				st.removeAttr(id, attr)
			}
			return goja.Undefined()
		})
	}
	urlAttr := func(prop string) {
		defAccessor(vm, p, prop, func(call goja.FunctionCall) goja.Value {
			return vm.ToValue(st.resolveURLAttr(doc.Attr(elem(call), prop)))
		}, func(call goja.FunctionCall) goja.Value {
			st.setAttr(elem(call), prop, argStr(call, 0))
			return goja.Undefined()
		})
	}
	urlAttr("href")
	urlAttr("src")
	urlAttr("action")
	defAccessor(vm, p, "type", func(call goja.FunctionCall) goja.Value {
		id := elem(call)
		if v, ok := doc.GetAttribute(id, "type"); ok {
			return vm.ToValue(strings.ToLower(v))
		}
		switch doc.TagName(id) {
		case "input":
			return vm.ToValue("text")
		case "button":
			return vm.ToValue("submit")
		}
		return vm.ToValue("")
	}, func(call goja.FunctionCall) goja.Value {
		st.setAttr(elem(call), "type", argStr(call, 0))
		return goja.Undefined()
	})
	defAccessor(vm, p, "value", func(call goja.FunctionCall) goja.Value {
		id := elem(call)
		if v, ok := doc.GetAttribute(id, "value"); ok {
			return vm.ToValue(v)
		}
		if doc.TagName(id) == "textarea" {
			return vm.ToValue(doc.TextContent(id))
		}
		return vm.ToValue("")
	}, func(call goja.FunctionCall) goja.Value {
		v := ""
		if !isNullish(call.Argument(0)) {
			v = call.Argument(0).String()
		}
		st.setAttr(elem(call), "value", v)
		return goja.Undefined()
	})
	defAccessor(vm, p, "defaultValue", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(doc.Attr(elem(call), "value"))
	}, nil)
	defAccessor(vm, p, "tabIndex", func(call goja.FunctionCall) goja.Value {
		id := elem(call)
		if v, ok := doc.GetAttribute(id, "tabindex"); ok {
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
				return vm.ToValue(n)
			}
		}
		switch doc.TagName(id) {
		case "a", "button", "input", "select", "textarea":
			return vm.ToValue(0)
		}
		return vm.ToValue(-1)
	}, func(call goja.FunctionCall) goja.Value {
		st.setAttr(elem(call), "tabindex", strconv.Itoa(int(call.Argument(0).ToInteger())))
		return goja.Undefined()
	})
	for _, dim := range []string{"width", "height"} {
		dim := dim
		defAccessor(vm, p, dim, func(call goja.FunctionCall) goja.Value {
			n, _ := strconv.Atoi(strings.TrimSpace(doc.Attr(elem(call), dim)))
			return vm.ToValue(n)
		}, func(call goja.FunctionCall) goja.Value {
			st.setAttr(elem(call), dim, strconv.Itoa(int(call.Argument(0).ToInteger())))
			return goja.Undefined()
		})
	}
	defAccessor(vm, p, "text", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(doc.TextContent(elem(call)))
	}, func(call goja.FunctionCall) goja.Value {
		st.setTextContent(elem(call), argStr(call, 0))
		return goja.Undefined()
	})

	defAccessor(vm, p, "innerHTML", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(st.innerHTML(elem(call)))
	}, func(call goja.FunctionCall) goja.Value {
		v := ""
		if !isNullish(call.Argument(0)) {
			v = call.Argument(0).String()
		}
		st.setInnerHTML(elem(call), v)
		return goja.Undefined()
	})
	defAccessor(vm, p, "outerHTML", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(st.outerHTML(elem(call)))
	}, func(call goja.FunctionCall) goja.Value {
		id := elem(call)
		pa := doc.Nodes[id].Parent
		if pa == dom.NoNode {
			return goja.Undefined()
		}
		kids := st.parseFragment(argStr(call, 0))
		ref := id
		for _, k := range kids {
			st.insert(pa, k, ref)
		}
		detachNode(doc, id)
		r.markMutated()
		return goja.Undefined()
	})
	defAccessor(vm, p, "innerText", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(doc.InnerText(elem(call)))
	}, func(call goja.FunctionCall) goja.Value {
		st.setTextContent(elem(call), argStr(call, 0))
		return goja.Undefined()
	})
	defAccessor(vm, p, "outerText", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(doc.InnerText(elem(call)))
	}, nil)

	// attributes
	defMethod(vm, p, "getAttribute", func(call goja.FunctionCall) goja.Value {
		return st.elemAttrOrNull(elem(call), argStr(call, 0))
	})
	defMethod(vm, p, "setAttribute", func(call goja.FunctionCall) goja.Value {
		id := elem(call)
		if st.nodeType(id) != 1 {
			return goja.Undefined()
		}
		st.setAttr(id, argStr(call, 0), argStr(call, 1))
		return goja.Undefined()
	})
	defMethod(vm, p, "removeAttribute", func(call goja.FunctionCall) goja.Value {
		st.removeAttr(elem(call), argStr(call, 0))
		return goja.Undefined()
	})
	defMethod(vm, p, "hasAttribute", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(doc.HasAttribute(elem(call), argStr(call, 0)))
	})
	defMethod(vm, p, "hasAttributes", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(len(doc.Nodes[elem(call)].Attrs) > 0)
	})
	defMethod(vm, p, "getAttributeNames", func(call goja.FunctionCall) goja.Value {
		var names []interface{}
		for _, a := range doc.Nodes[elem(call)].Attrs {
			names = append(names, a.Name)
		}
		return vm.NewArray(names...)
	})
	defMethod(vm, p, "toggleAttribute", func(call goja.FunctionCall) goja.Value {
		id, name := elem(call), argStr(call, 0)
		has := doc.HasAttribute(id, name)
		want := !has
		if !isNullish(call.Argument(1)) {
			want = call.Argument(1).ToBoolean()
		}
		if want && !has {
			st.setAttr(id, name, "")
		} else if !want && has {
			st.removeAttr(id, name)
		}
		return vm.ToValue(want)
	})
	defAccessor(vm, p, "attributes", func(call goja.FunctionCall) goja.Value {
		id := elem(call)
		var items []interface{}
		byName := map[string]*goja.Object{}
		for _, a := range doc.Nodes[id].Attrs {
			o := vm.NewObject()
			_ = o.Set("name", a.Name)
			_ = o.Set("localName", a.Name)
			_ = o.Set("value", a.Value)
			_ = o.Set("nodeValue", a.Value)
			_ = o.Set("nodeType", 2)
			items = append(items, o)
			byName[a.Name] = o
		}
		arr := vm.NewArray(items...)
		defMethod(vm, arr, "item", func(c goja.FunctionCall) goja.Value {
			i := int(c.Argument(0).ToInteger())
			if i < 0 || i >= len(items) {
				return goja.Null()
			}
			return vm.ToValue(items[i])
		})
		defMethod(vm, arr, "getNamedItem", func(c goja.FunctionCall) goja.Value {
			if o, ok := byName[strings.ToLower(argStr(c, 0))]; ok {
				return o
			}
			return goja.Null()
		})
		return arr
	}, nil)

	defAccessor(vm, p, "classList", func(call goja.FunctionCall) goja.Value {
		return st.classList(elem(call))
	}, func(call goja.FunctionCall) goja.Value {
		st.setAttr(elem(call), "class", argStr(call, 0))
		return goja.Undefined()
	})
	defAccessor(vm, p, "dataset", func(call goja.FunctionCall) goja.Value {
		id := elem(call)
		if o, ok := st.datasets[id]; ok {
			return o
		}
		o := vm.NewDynamicObject(&datasetHandler{st: st, id: id})
		st.datasets[id] = o
		return o
	}, nil)
	defAccessor(vm, p, "style", func(call goja.FunctionCall) goja.Value {
		id := elem(call)
		if o, ok := st.styles[id]; ok {
			return o
		}
		o := vm.NewDynamicObject(&styleHandler{st: st, id: id, funcs: map[string]goja.Value{}})
		st.styles[id] = o
		return o
	}, func(call goja.FunctionCall) goja.Value {
		st.setAttr(elem(call), "style", argStr(call, 0))
		return goja.Undefined()
	})

	// selectors
	defMethod(vm, p, "matches", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(doc.MatchesSelector(elem(call), argStr(call, 0)))
	})
	defMethod(vm, p, "webkitMatchesSelector", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(doc.MatchesSelector(elem(call), argStr(call, 0)))
	})
	defMethod(vm, p, "closest", func(call goja.FunctionCall) goja.Value {
		sel := argStr(call, 0)
		for cur := elem(call); cur != dom.NoNode && st.isElement(cur); cur = doc.Nodes[cur].Parent {
			if doc.MatchesSelector(cur, sel) {
				return st.wrap(cur)
			}
		}
		return goja.Null()
	})

	// insertAdjacent*
	adjacent := func(call goja.FunctionCall, nodes func() []dom.NodeID) {
		id := elem(call)
		pos := strings.ToLower(argStr(call, 0))
		pa := doc.Nodes[id].Parent
		ns := nodes()
		switch pos {
		case "beforebegin":
			if pa != dom.NoNode {
				st.insertMany(pa, ns, id)
			}
		case "afterbegin":
			st.insertMany(id, ns, doc.Nodes[id].FirstChild)
		case "beforeend":
			st.insertMany(id, ns, dom.NoNode)
		case "afterend":
			if pa != dom.NoNode {
				st.insertMany(pa, ns, doc.Nodes[id].NextSibling)
			}
		default:
			throwNamed(vm, "SyntaxError", "The value provided ('"+pos+"') is not one of 'beforebegin', 'afterbegin', 'beforeend', or 'afterend'.")
		}
	}
	defMethod(vm, p, "insertAdjacentHTML", func(call goja.FunctionCall) goja.Value {
		adjacent(call, func() []dom.NodeID { return st.parseFragment(argStr(call, 1)) })
		return goja.Undefined()
	})
	defMethod(vm, p, "insertAdjacentText", func(call goja.FunctionCall) goja.Value {
		adjacent(call, func() []dom.NodeID {
			st.alloc(1)
			return []dom.NodeID{doc.NewText(argStr(call, 1))}
		})
		return goja.Undefined()
	})
	defMethod(vm, p, "insertAdjacentElement", func(call goja.FunctionCall) goja.Value {
		adjacent(call, func() []dom.NodeID { return []dom.NodeID{st.argNode(call, 1)} })
		return call.Argument(1)
	})

	// geometry & focus stubs
	zeroAcc := func(names ...string) {
		for _, n := range names {
			defAccessor(vm, p, n, func(call goja.FunctionCall) goja.Value { return vm.ToValue(0) }, func(call goja.FunctionCall) goja.Value { return goja.Undefined() })
		}
	}
	zeroAcc("offsetWidth", "offsetHeight", "offsetTop", "offsetLeft", "clientWidth", "clientHeight",
		"clientTop", "clientLeft", "scrollTop", "scrollLeft", "scrollWidth", "scrollHeight")
	defAccessor(vm, p, "offsetParent", func(call goja.FunctionCall) goja.Value { return goja.Null() }, nil)
	defMethod(vm, p, "getBoundingClientRect", func(call goja.FunctionCall) goja.Value {
		o := vm.NewObject()
		for _, k := range []string{"x", "y", "width", "height", "top", "left", "right", "bottom"} {
			_ = o.Set(k, 0)
		}
		return o
	})
	defMethod(vm, p, "getClientRects", func(call goja.FunctionCall) goja.Value { return vm.NewArray() })
	for _, n := range []string{"scrollIntoView", "scrollTo", "scrollBy", "setPointerCapture", "releasePointerCapture", "showModal", "show", "close"} {
		defMethod(vm, p, n, func(call goja.FunctionCall) goja.Value { return goja.Undefined() })
	}
	defMethod(vm, p, "focus", func(call goja.FunctionCall) goja.Value {
		st.active = elem(call)
		return goja.Undefined()
	})
	defMethod(vm, p, "blur", func(call goja.FunctionCall) goja.Value {
		if st.active == elem(call) {
			st.active = dom.NoNode
		}
		return goja.Undefined()
	})
	defMethod(vm, p, "click", func(call goja.FunctionCall) goja.Value {
		id := elem(call)
		if doc.HasAttribute(id, "disabled") {
			return goja.Undefined()
		}
		ev := newGoEvent(r, "click", true, true)
		_ = ev.Set("isTrusted", false)
		_ = ev.Set("button", 0)
		dispatchEventCore(r, st.buildPath(id), ev, false)
		return goja.Undefined()
	})
	defMethod(vm, p, "animate", func(call goja.FunctionCall) goja.Value {
		o := vm.NewObject()
		for _, n := range []string{"cancel", "finish", "play", "pause"} {
			defMethod(vm, o, n, func(call goja.FunctionCall) goja.Value { return goja.Undefined() })
		}
		return o
	})
	defAccessor(vm, p, "isContentEditable", func(call goja.FunctionCall) goja.Value { return vm.ToValue(false) }, nil)
}

func (st *bridgeState) firstTitle() dom.NodeID {
	doc := st.r.doc
	if doc.Valid(doc.Head) {
		if t := doc.QuerySelector(doc.Head, "title"); t != dom.NoNode {
			return t
		}
	}
	return doc.QuerySelector(doc.Root, "title")
}

func (st *bridgeState) installDocument() {
	vm, r, doc := st.vm, st.r, st.r.doc
	d := r.documentObj
	global := vm.GlobalObject()

	consts := map[string]interface{}{
		"nodeName": "#document", "compatMode": "CSS1Compat", "characterSet": "UTF-8", "charset": "UTF-8",
		"inputEncoding": "UTF-8", "contentType": "text/html", "referrer": "", "visibilityState": "visible",
		"hidden": false, "designMode": "off", "dir": "", "lastModified": "", "xmlVersion": nil,
	}
	for k, v := range consts {
		if k == "xmlVersion" {
			continue
		}
		_ = d.DefineDataProperty(k, vm.ToValue(v), goja.FLAG_FALSE, goja.FLAG_TRUE, goja.FLAG_TRUE)
	}
	_ = d.DefineDataProperty("nodeType", vm.ToValue(9), goja.FLAG_FALSE, goja.FLAG_TRUE, goja.FLAG_TRUE)
	_ = d.DefineDataProperty("defaultView", global, goja.FLAG_FALSE, goja.FLAG_TRUE, goja.FLAG_TRUE)

	getter := func(name string, f func() goja.Value) {
		defAccessor(vm, d, name, func(call goja.FunctionCall) goja.Value { return f() }, nil)
	}
	getter("body", func() goja.Value { return st.wrap(doc.Body) })
	getter("head", func() goja.Value { return st.wrap(doc.Head) })
	getter("documentElement", func() goja.Value { return st.wrap(doc.HTML) })
	getter("doctype", func() goja.Value {
		for _, c := range childIDs(doc, doc.Root) {
			if st.nodeType(c) == 10 {
				return st.wrap(c)
			}
		}
		return goja.Null()
	})
	getter("URL", func() goja.Value { return vm.ToValue(r.baseURL) })
	getter("documentURI", func() goja.Value { return vm.ToValue(r.baseURL) })
	getter("baseURI", func() goja.Value {
		if b := r.effectiveBaseURL(); b != nil {
			return vm.ToValue(b.String())
		}
		return vm.ToValue("about:blank")
	})
	getter("domain", func() goja.Value {
		if r.parsedBase != nil {
			return vm.ToValue(r.parsedBase.Hostname())
		}
		return vm.ToValue("")
	})
	getter("readyState", func() goja.Value { return vm.ToValue(r.readyState) })
	getter("currentScript", func() goja.Value {
		if r.currentScript == dom.NoNode || !doc.Valid(r.currentScript) {
			return goja.Null()
		}
		return st.wrap(r.currentScript)
	})
	getter("activeElement", func() goja.Value {
		if st.active != dom.NoNode && doc.Valid(st.active) && isConnected(doc, st.active) {
			return st.wrap(st.active)
		}
		if doc.Valid(doc.Body) {
			return st.wrap(doc.Body)
		}
		return goja.Null()
	})
	getter("scrollingElement", func() goja.Value { return st.wrap(doc.HTML) })
	getter("scripts", func() goja.Value { return st.nodeList(doc.QuerySelectorAll(doc.Root, "script")) })
	getter("forms", func() goja.Value { return st.nodeList(doc.QuerySelectorAll(doc.Root, "form")) })
	getter("images", func() goja.Value { return st.nodeList(doc.QuerySelectorAll(doc.Root, "img")) })
	getter("links", func() goja.Value { return st.nodeList(doc.QuerySelectorAll(doc.Root, "a[href], area[href]")) })
	getter("anchors", func() goja.Value { return st.nodeList(doc.QuerySelectorAll(doc.Root, "a[name]")) })
	getter("all", func() goja.Value { return st.nodeList(st.byTag(doc.Root, "*")) })
	getter("fullscreenElement", func() goja.Value { return goja.Null() })

	defAccessor(vm, d, "title", func(call goja.FunctionCall) goja.Value {
		if doc.Title != "" {
			return vm.ToValue(doc.Title)
		}
		if t := st.firstTitle(); t != dom.NoNode {
			return vm.ToValue(strings.Join(strings.Fields(doc.TextContent(t)), " "))
		}
		return vm.ToValue("")
	}, func(call goja.FunctionCall) goja.Value {
		v := argStr(call, 0)
		doc.Title = v
		t := st.firstTitle()
		if t == dom.NoNode && doc.Valid(doc.Head) {
			st.alloc(2)
			t = doc.NewElement(dom.LookupTag("title"), "")
			linkNode(doc, doc.Head, t, dom.NoNode)
		}
		if t != dom.NoNode {
			st.setTextContent(t, v)
		}
		r.markMutated()
		return goja.Undefined()
	})
	defAccessor(vm, d, "location", func(call goja.FunctionCall) goja.Value {
		if r.locationObj == nil {
			return goja.Null()
		}
		return r.locationObj
	}, func(call goja.FunctionCall) goja.Value {
		if err := r.setRedirect(argStr(call, 0)); err != nil {
			panic(vm.NewTypeError(err.Error()))
		}
		return goja.Undefined()
	})
	defAccessor(vm, d, "cookie", func(call goja.FunctionCall) goja.Value {
		return vm.ToValue(st.cookieString())
	}, func(call goja.FunctionCall) goja.Value {
		st.setCookie(argStr(call, 0))
		return goja.Undefined()
	})

	m := func(name string, f func(call goja.FunctionCall) goja.Value) { defMethod(vm, d, name, f) }
	m("getElementById", func(call goja.FunctionCall) goja.Value {
		key := argStr(call, 0)
		if key == "" {
			return goja.Null()
		}
		if id := doc.GetElementByID(key); id != dom.NoNode && isConnected(doc, id) {
			return st.wrap(id)
		}
		var found dom.NodeID = dom.NoNode
		doc.Walk(doc.Root, func(id dom.NodeID) bool {
			if doc.Nodes[id].Type == dom.ElementNode && doc.Nodes[id].ElemID == key {
				found = id
				return false
			}
			return true
		})
		if found != dom.NoNode {
			doc.IDIndex[key] = found
			return st.wrap(found)
		}
		return goja.Null()
	})
	m("createElement", func(call goja.FunctionCall) goja.Value {
		name := strings.ToLower(strings.TrimSpace(argStr(call, 0)))
		if name == "" || strings.ContainsAny(name, " \t\n\r\f/<>\"'=") {
			throwNamed(vm, "InvalidCharacterError", "String contains an invalid character")
		}
		if !r.canAllocNodes(1) {
			r.throwDOMQuota()
		}
		tag := dom.LookupTag(name)
		custom := ""
		if tag == dom.TagUnknown {
			custom = name
		}
		return st.wrap(doc.NewElement(tag, custom))
	})
	m("createElementNS", func(call goja.FunctionCall) goja.Value {
		name := strings.ToLower(strings.TrimSpace(argStr(call, 1)))
		if name == "" {
			throwNamed(vm, "InvalidCharacterError", "String contains an invalid character")
		}
		st.alloc(1)
		tag := dom.LookupTag(name)
		custom := ""
		if tag == dom.TagUnknown {
			custom = name
		}
		return st.wrap(doc.NewElement(tag, custom))
	})
	m("createTextNode", func(call goja.FunctionCall) goja.Value {
		st.alloc(1)
		return st.wrap(doc.NewText(argStr(call, 0)))
	})
	m("createComment", func(call goja.FunctionCall) goja.Value {
		st.alloc(1)
		return st.wrap(doc.NewComment(argStr(call, 0)))
	})
	m("createDocumentFragment", func(call goja.FunctionCall) goja.Value {
		st.alloc(1)
		id := doc.NewElement(dom.TagUnknown, "#document-fragment")
		r.fragments[id] = true
		return st.wrap(id)
	})
	m("createEvent", func(call goja.FunctionCall) goja.Value {
		ev := newGoEvent(r, "", false, false)
		_ = ev.Set("isTrusted", false)
		defMethod(vm, ev, "initEvent", func(c goja.FunctionCall) goja.Value {
			_ = ev.Set("type", argStr(c, 0))
			_ = ev.Set("bubbles", c.Argument(1).ToBoolean())
			_ = ev.Set("cancelable", c.Argument(2).ToBoolean())
			return goja.Undefined()
		})
		return ev
	})
	m("importNode", func(call goja.FunctionCall) goja.Value {
		id := st.argNode(call, 0)
		deep := call.Argument(1).ToBoolean()
		n := 1
		if deep {
			n = countSubtree(doc, id)
		}
		st.alloc(n)
		return st.wrap(cloneInto(doc, doc, id, deep, r.fragments))
	})
	m("adoptNode", func(call goja.FunctionCall) goja.Value { return call.Argument(0) })
	m("getElementsByName", func(call goja.FunctionCall) goja.Value {
		var out []dom.NodeID
		want := argStr(call, 0)
		doc.Walk(doc.Root, func(id dom.NodeID) bool {
			if doc.Nodes[id].Type == dom.ElementNode && doc.Attr(id, "name") == want {
				out = append(out, id)
			}
			return true
		})
		return st.nodeList(out)
	})
	write := func(call goja.FunctionCall, nl bool) goja.Value {
		var sb strings.Builder
		for _, a := range call.Arguments {
			sb.WriteString(a.String())
		}
		if nl {
			sb.WriteByte('\n')
		}
		target := doc.Body
		if !doc.Valid(target) {
			target = doc.HTML
		}
		if !doc.Valid(target) {
			return goja.Undefined()
		}
		kids := st.parseFragment(sb.String())
		conn := isConnected(doc, target)
		for _, k := range kids {
			linkNode(doc, target, k, dom.NoNode)
			if conn {
				indexSubtree(doc, k)
			}
		}
		r.markMutated()
		return goja.Undefined()
	}
	m("write", func(call goja.FunctionCall) goja.Value { return write(call, false) })
	m("writeln", func(call goja.FunctionCall) goja.Value { return write(call, true) })
	m("open", func(call goja.FunctionCall) goja.Value { return d })
	m("close", func(call goja.FunctionCall) goja.Value { return goja.Undefined() })
	m("hasFocus", func(call goja.FunctionCall) goja.Value { return vm.ToValue(true) })
	m("elementFromPoint", func(call goja.FunctionCall) goja.Value { return goja.Null() })
	m("elementsFromPoint", func(call goja.FunctionCall) goja.Value { return vm.NewArray() })
	m("getSelection", func(call goja.FunctionCall) goja.Value { return goja.Null() })
	m("execCommand", func(call goja.FunctionCall) goja.Value { return vm.ToValue(false) })
	m("queryCommandSupported", func(call goja.FunctionCall) goja.Value { return vm.ToValue(false) })
	m("createRange", func(call goja.FunctionCall) goja.Value {
		o := vm.NewObject()
		for _, n := range []string{"setStart", "setEnd", "selectNodeContents", "selectNode", "collapse", "detach"} {
			defMethod(vm, o, n, func(call goja.FunctionCall) goja.Value { return goja.Undefined() })
		}
		defMethod(vm, o, "createContextualFragment", func(c goja.FunctionCall) goja.Value {
			st.alloc(1)
			fid := doc.NewElement(dom.TagUnknown, "#document-fragment")
			r.fragments[fid] = true
			for _, k := range st.parseFragment(argStr(c, 0)) {
				linkNode(doc, fid, k, dom.NoNode)
			}
			return st.wrap(fid)
		})
		defMethod(vm, o, "getBoundingClientRect", func(c goja.FunctionCall) goja.Value { return vm.NewObject() })
		return o
	})
}

// installWindowExtras installs window-level APIs that need element access
// (getComputedStyle) plus window.document.
func (st *bridgeState) installWindowExtras() {
	vm, r, doc := st.vm, st.r, st.r.doc
	global := vm.GlobalObject()
	defaultDisplay := func(id dom.NodeID) string {
		if doc.HasAttribute(id, "hidden") {
			return "none"
		}
		n := &doc.Nodes[id]
		if dom.IsHiddenTag(n.Tag) {
			return "none"
		}
		switch doc.TagName(id) {
		case "span", "a", "b", "i", "em", "strong", "small", "code", "label", "img", "input", "button", "select", "textarea", "sub", "sup", "abbr", "u", "s", "br":
			return "inline"
		case "li":
			return "list-item"
		case "table":
			return "table"
		case "tr":
			return "table-row"
		case "td", "th":
			return "table-cell"
		}
		return "block"
	}
	defValue(global, "getComputedStyle", vm.ToValue(func(call goja.FunctionCall) goja.Value {
		id, ok := st.idOfValue(call.Argument(0))
		if !ok || st.nodeType(id) != 1 {
			panic(vm.NewTypeError("Argument 1 of Window.getComputedStyle is not an Element."))
		}
		h := &styleHandler{st: st, id: id, funcs: map[string]goja.Value{}}
		defaults := map[string]string{
			"display": defaultDisplay(id), "visibility": "visible", "position": "static", "opacity": "1",
			"color": "rgb(0, 0, 0)", "background-color": "rgba(0, 0, 0, 0)", "font-size": "16px",
			"font-family": "serif", "font-weight": "400", "width": "auto", "height": "auto",
			"overflow": "visible", "z-index": "auto", "cursor": "auto", "pointer-events": "auto",
		}
		ch := &computedStyle{h: h, defaults: defaults}
		return vm.NewDynamicObject(ch)
	}))
	_ = global.Set("document", r.documentObj)
}

// computedStyle is a read-only view over inline declarations + defaults.
type computedStyle struct {
	h        *styleHandler
	defaults map[string]string
}

func (c *computedStyle) Get(key string) goja.Value {
	vm := c.h.st.vm
	switch key {
	case "getPropertyValue":
		return vm.ToValue(func(call goja.FunctionCall) goja.Value {
			n := cssPropName(argStr(call, 0))
			if d, ok := c.h.get(n); ok {
				return vm.ToValue(d.value)
			}
			return vm.ToValue(c.defaults[n])
		})
	case "getPropertyPriority":
		return vm.ToValue(func(call goja.FunctionCall) goja.Value { return vm.ToValue("") })
	case "setProperty", "removeProperty":
		return vm.ToValue(func(call goja.FunctionCall) goja.Value {
			panic(newNamedError(vm, "NoModificationAllowedError", "computed style is read-only"))
		})
	case "length", "cssText":
		return c.h.Get(key)
	}
	if key == "" || key == "then" || key == "toJSON" {
		return nil
	}
	n := cssPropName(key)
	if d, ok := c.h.get(n); ok {
		return vm.ToValue(d.value)
	}
	if v, ok := c.defaults[n]; ok {
		return vm.ToValue(v)
	}
	return c.h.Get(key)
}
func (c *computedStyle) Set(key string, val goja.Value) bool { return false }
func (c *computedStyle) Has(key string) bool                 { return c.h.Has(key) }
func (c *computedStyle) Delete(key string) bool              { return false }
func (c *computedStyle) Keys() []string                      { return c.h.Keys() }

package dom

import "strings"

// NodeID is a compact index into Document.Nodes.
type NodeID int32

// NoNode represents an absent node reference.
const NoNode NodeID = -1

// NodeType identifies the kind of DOM node.
type NodeType uint8

const (
	DocumentNode NodeType = iota
	ElementNode
	TextNode
	CommentNode
	DoctypeNode
)

// Attr is a single HTML element attribute with a canonical lowercase Name.
type Attr struct {
	Name  string
	Value string
}

// Node is a compact, arena-allocated DOM node stored contiguously in Document.Nodes.
type Node struct {
	ID          NodeID
	Type        NodeType
	Tag         TagAtom
	Removed     bool
	CustomTag   string
	Data        string
	ElemID      string
	Classes     []string
	Attrs       []Attr
	Parent      NodeID
	FirstChild  NodeID
	LastChild   NodeID
	PrevSibling NodeID
	NextSibling NodeID
}

// Document owns the flat node arena and fast lookup structures for an HTML document.
type Document struct {
	Nodes      []Node
	Root       NodeID
	HTML       NodeID
	Head       NodeID
	Body       NodeID
	Title      string
	BaseHref   string
	FaviconURL string

	IDIndex    map[string]NodeID
	attrArena  []Attr
	classArena []string
}

// NewDocument creates an arena-backed Document pre-sized for estNodes nodes.
func NewDocument(estNodes int) *Document {
	if estNodes < 16 {
		estNodes = 16
	}
	doc := &Document{
		Nodes:      make([]Node, 1, estNodes),
		Root:       0,
		HTML:       NoNode,
		Head:       NoNode,
		Body:       NoNode,
		IDIndex:    make(map[string]NodeID, 16),
		attrArena:  make([]Attr, 0, estNodes),
		classArena: make([]string, 0, estNodes),
	}
	doc.Nodes[0] = Node{
		ID:          0,
		Type:        DocumentNode,
		Parent:      NoNode,
		FirstChild:  NoNode,
		LastChild:   NoNode,
		PrevSibling: NoNode,
		NextSibling: NoNode,
	}
	return doc
}

// NodeCount returns the total number of allocated nodes in the arena.
func (d *Document) NodeCount() int {
	return len(d.Nodes)
}

// Valid reports whether id points to a live, non-removed node in d.
func (d *Document) Valid(id NodeID) bool {
	return id >= 0 && int(id) < len(d.Nodes) && !d.Nodes[id].Removed
}

// Node returns a pointer to the node at id. Callers must not hold the pointer
// across operations that grow d.Nodes.
func (d *Document) Node(id NodeID) *Node {
	if id < 0 || int(id) >= len(d.Nodes) {
		return nil
	}
	return &d.Nodes[id]
}

// NewElement allocates a new ElementNode in the arena and returns its NodeID.
func (d *Document) NewElement(tag TagAtom, customTag string) NodeID {
	id := NodeID(len(d.Nodes))
	if tag != TagUnknown {
		customTag = ""
	} else if customTag != "" {
		customTag = lowerASCIIString(customTag)
	}
	d.Nodes = append(d.Nodes, Node{
		ID:          id,
		Type:        ElementNode,
		Tag:         tag,
		CustomTag:   customTag,
		Parent:      NoNode,
		FirstChild:  NoNode,
		LastChild:   NoNode,
		PrevSibling: NoNode,
		NextSibling: NoNode,
	})
	return id
}

// NewText allocates a new TextNode in the arena and returns its NodeID.
func (d *Document) NewText(text string) NodeID {
	id := NodeID(len(d.Nodes))
	d.Nodes = append(d.Nodes, Node{
		ID:          id,
		Type:        TextNode,
		Data:        text,
		Parent:      NoNode,
		FirstChild:  NoNode,
		LastChild:   NoNode,
		PrevSibling: NoNode,
		NextSibling: NoNode,
	})
	return id
}

// NewComment allocates a new CommentNode in the arena and returns its NodeID.
func (d *Document) NewComment(text string) NodeID {
	id := NodeID(len(d.Nodes))
	d.Nodes = append(d.Nodes, Node{
		ID:          id,
		Type:        CommentNode,
		Data:        text,
		Parent:      NoNode,
		FirstChild:  NoNode,
		LastChild:   NoNode,
		PrevSibling: NoNode,
		NextSibling: NoNode,
	})
	return id
}

// NewDoctype allocates a new DoctypeNode in the arena and returns its NodeID.
func (d *Document) NewDoctype(name string) NodeID {
	id := NodeID(len(d.Nodes))
	d.Nodes = append(d.Nodes, Node{
		ID:          id,
		Type:        DoctypeNode,
		Data:        name,
		Parent:      NoNode,
		FirstChild:  NoNode,
		LastChild:   NoNode,
		PrevSibling: NoNode,
		NextSibling: NoNode,
	})
	return id
}

// TagName returns the lowercase tag name of an element node (or "" for non-elements).
func (d *Document) TagName(id NodeID) string {
	if id < 0 || int(id) >= len(d.Nodes) {
		return ""
	}
	n := &d.Nodes[id]
	if n.Type != ElementNode {
		return ""
	}
	if n.Tag != TagUnknown {
		return n.Tag.String()
	}
	return n.CustomTag
}

// AppendChild appends child as the last child of parent. If child already has a parent,
// it is detached first.
func (d *Document) AppendChild(parent, child NodeID) {
	if !d.Valid(parent) || !d.Valid(child) || parent == child {
		return
	}
	if d.Nodes[child].Parent != NoNode {
		d.detach(child)
	}
	p := &d.Nodes[parent]
	c := &d.Nodes[child]
	c.Parent = parent
	c.PrevSibling = p.LastChild
	c.NextSibling = NoNode
	if p.LastChild != NoNode {
		d.Nodes[p.LastChild].NextSibling = child
	} else {
		p.FirstChild = child
	}
	p.LastChild = child
}

// InsertBefore inserts newChild immediately before refChild under parent.
// If refChild is NoNode, newChild is appended to parent.
func (d *Document) InsertBefore(parent, newChild, refChild NodeID) {
	if refChild == NoNode {
		d.AppendChild(parent, newChild)
		return
	}
	if !d.Valid(parent) || !d.Valid(newChild) || !d.Valid(refChild) || parent == newChild || newChild == refChild {
		return
	}
	if d.Nodes[refChild].Parent != parent {
		d.AppendChild(parent, newChild)
		return
	}
	if d.Nodes[newChild].Parent != NoNode {
		d.detach(newChild)
	}
	prev := d.Nodes[refChild].PrevSibling
	d.Nodes[newChild].Parent = parent
	d.Nodes[newChild].PrevSibling = prev
	d.Nodes[newChild].NextSibling = refChild
	d.Nodes[refChild].PrevSibling = newChild
	if prev != NoNode {
		d.Nodes[prev].NextSibling = newChild
	} else {
		d.Nodes[parent].FirstChild = newChild
	}
}

func (d *Document) detach(id NodeID) {
	n := &d.Nodes[id]
	p := n.Parent
	if p == NoNode {
		return
	}
	prev := n.PrevSibling
	next := n.NextSibling
	if prev != NoNode {
		d.Nodes[prev].NextSibling = next
	} else {
		d.Nodes[p].FirstChild = next
	}
	if next != NoNode {
		d.Nodes[next].PrevSibling = prev
	} else {
		d.Nodes[p].LastChild = prev
	}
	n.Parent = NoNode
	n.PrevSibling = NoNode
	n.NextSibling = NoNode
}

// RemoveNode unlinks id from the DOM tree and marks it (and its subtree) removed.
func (d *Document) RemoveNode(id NodeID) {
	if !d.Valid(id) || id == d.Root {
		return
	}
	d.detach(id)
	d.markRemovedSubtree(id)
}

func (d *Document) markRemovedSubtree(id NodeID) {
	n := &d.Nodes[id]
	n.Removed = true
	if n.ElemID != "" {
		if indexed, ok := d.IDIndex[n.ElemID]; ok && indexed == id {
			delete(d.IDIndex, n.ElemID)
		}
	}
	for c := n.FirstChild; c != NoNode; c = d.Nodes[c].NextSibling {
		d.markRemovedSubtree(c)
	}
}

// AddAttrsBulk attaches a batch of pre-lowercased attributes to an element using
// the document's contiguous attribute and class arenas (zero per-node slice allocations).
func (d *Document) AddAttrsBulk(id NodeID, attrs []Attr) {
	if !d.Valid(id) || len(attrs) == 0 {
		return
	}
	start := len(d.attrArena)
	d.attrArena = append(d.attrArena, attrs...)
	end := len(d.attrArena)
	// 3-index slice ensures any later append on Node.Attrs won't overwrite adjacent arena entries.
	n := &d.Nodes[id]
	n.Attrs = d.attrArena[start:end:end]

	for i := start; i < end; i++ {
		a := d.attrArena[i]
		switch a.Name {
		case "id":
			if a.Value != "" {
				n.ElemID = a.Value
				if _, exists := d.IDIndex[a.Value]; !exists {
					d.IDIndex[a.Value] = id
				}
			}
		case "class":
			if a.Value != "" {
				n.Classes = d.splitClassesArena(a.Value)
			}
		}
	}
}

func (d *Document) splitClassesArena(raw string) []string {
	start := len(d.classArena)
	i := 0
	n := len(raw)
	for i < n {
		for i < n && isASCIIWhitespace(raw[i]) {
			i++
		}
		if i >= n {
			break
		}
		j := i
		for j < n && !isASCIIWhitespace(raw[j]) {
			j++
		}
		d.classArena = append(d.classArena, raw[i:j])
		i = j
	}
	end := len(d.classArena)
	if end == start {
		return nil
	}
	return d.classArena[start:end:end]
}

func isASCIIWhitespace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f'
}

// SetAttribute sets or updates an attribute on an element node, keeping ElemID,
// IDIndex, and Classes in sync.
func (d *Document) SetAttribute(id NodeID, name, value string) {
	if !d.Valid(id) || d.Nodes[id].Type != ElementNode {
		return
	}
	lname := lowerASCIIString(name)
	n := &d.Nodes[id]
	updated := false
	for i := range n.Attrs {
		if n.Attrs[i].Name == lname {
			n.Attrs[i].Value = value
			updated = true
			break
		}
	}
	if !updated {
		n.Attrs = append(n.Attrs, Attr{Name: lname, Value: value})
	}
	switch lname {
	case "id":
		if n.ElemID != "" && n.ElemID != value {
			if cur, ok := d.IDIndex[n.ElemID]; ok && cur == id {
				delete(d.IDIndex, n.ElemID)
			}
		}
		n.ElemID = value
		if value != "" {
			d.IDIndex[value] = id
		}
	case "class":
		n.Classes = d.splitClassesArena(value)
	}
}

// RemoveAttribute deletes an attribute from an element node.
func (d *Document) RemoveAttribute(id NodeID, name string) {
	if !d.Valid(id) || d.Nodes[id].Type != ElementNode {
		return
	}
	lname := lowerASCIIString(name)
	n := &d.Nodes[id]
	for i := range n.Attrs {
		if n.Attrs[i].Name == lname {
			// Copy before mutating to avoid aliasing arena backing array if needed.
			next := make([]Attr, 0, len(n.Attrs)-1)
			next = append(next, n.Attrs[:i]...)
			next = append(next, n.Attrs[i+1:]...)
			n.Attrs = next
			break
		}
	}
	switch lname {
	case "id":
		if n.ElemID != "" {
			if cur, ok := d.IDIndex[n.ElemID]; ok && cur == id {
				delete(d.IDIndex, n.ElemID)
			}
			n.ElemID = ""
		}
	case "class":
		n.Classes = nil
	}
}

// GetAttribute retrieves an attribute value by name (ASCII case-insensitive).
func (d *Document) GetAttribute(id NodeID, name string) (string, bool) {
	if !d.Valid(id) {
		return "", false
	}
	lname := lowerASCIIString(name)
	for _, a := range d.Nodes[id].Attrs {
		if a.Name == lname {
			return a.Value, true
		}
	}
	return "", false
}

// Attr returns an attribute value or "" if absent.
func (d *Document) Attr(id NodeID, name string) string {
	v, _ := d.GetAttribute(id, name)
	return v
}

// HasAttribute reports whether the element has the named attribute.
func (d *Document) HasAttribute(id NodeID, name string) bool {
	_, ok := d.GetAttribute(id, name)
	return ok
}

// HasClass reports whether the element has the given CSS class token.
func (d *Document) HasClass(id NodeID, class string) bool {
	if !d.Valid(id) || class == "" {
		return false
	}
	for _, c := range d.Nodes[id].Classes {
		if c == class {
			return true
		}
	}
	return false
}

// SetText sets the text content of a node. For TextNode/CommentNode it updates Data;
// for ElementNode it removes existing children and appends a single TextNode.
func (d *Document) SetText(id NodeID, text string) {
	if !d.Valid(id) {
		return
	}
	n := &d.Nodes[id]
	if n.Type == TextNode || n.Type == CommentNode {
		n.Data = text
		return
	}
	if n.Type != ElementNode {
		return
	}
	// Remove all existing children.
	for c := n.FirstChild; c != NoNode; {
		next := d.Nodes[c].NextSibling
		d.RemoveNode(c)
		c = next
	}
	if text != "" {
		txtID := d.NewText(text)
		d.AppendChild(id, txtID)
	}
}

// TextContent returns the raw concatenated text of all descendant TextNodes.
func (d *Document) TextContent(id NodeID) string {
	if !d.Valid(id) {
		return ""
	}
	if d.Nodes[id].Type == TextNode {
		return d.Nodes[id].Data
	}
	var sb strings.Builder
	d.collectText(id, &sb, false)
	return sb.String()
}

// InnerText returns visible text content under id, skipping <script>, <style>, <head>, and <template>.
func (d *Document) InnerText(id NodeID) string {
	if !d.Valid(id) {
		return ""
	}
	if d.Nodes[id].Type == TextNode {
		return d.Nodes[id].Data
	}
	var sb strings.Builder
	d.collectText(id, &sb, true)
	return sb.String()
}

func (d *Document) collectText(id NodeID, sb *strings.Builder, skipHidden bool) {
	n := &d.Nodes[id]
	if n.Removed {
		return
	}
	if n.Type == TextNode {
		sb.WriteString(n.Data)
		return
	}
	if n.Type == ElementNode && skipHidden && IsHiddenTag(n.Tag) {
		return
	}
	for c := n.FirstChild; c != NoNode; c = d.Nodes[c].NextSibling {
		d.collectText(c, sb, skipHidden)
	}
}

// GetElementByID performs an O(1) lookup by element ID attribute.
func (d *Document) GetElementByID(elemID string) NodeID {
	if elemID == "" {
		return NoNode
	}
	if id, ok := d.IDIndex[elemID]; ok && d.Valid(id) && d.Nodes[id].ElemID == elemID {
		return id
	}
	return NoNode
}

// GetElementsByTag returns all live ElementNodes matching tag in document pre-order.
func (d *Document) GetElementsByTag(tag TagAtom) []NodeID {
	var out []NodeID
	d.Walk(d.Root, func(id NodeID) bool {
		n := &d.Nodes[id]
		if n.Type == ElementNode && n.Tag == tag {
			out = append(out, id)
		}
		return true
	})
	return out
}

// Walk traverses the live subtree rooted at root in pre-order.
// Returning false from fn stops the entire traversal.
func (d *Document) Walk(root NodeID, fn func(id NodeID) bool) {
	if !d.Valid(root) {
		return
	}
	d.walkRec(root, fn)
}

func (d *Document) walkRec(id NodeID, fn func(id NodeID) bool) bool {
	if !d.Valid(id) {
		return true
	}
	if !fn(id) {
		return false
	}
	for c := d.Nodes[id].FirstChild; c != NoNode; c = d.Nodes[c].NextSibling {
		if !d.walkRec(c, fn) {
			return false
		}
	}
	return true
}

// OuterHTML serializes a node and its descendants to HTML (useful for debugging and mods).
func (d *Document) OuterHTML(id NodeID) string {
	if !d.Valid(id) {
		return ""
	}
	var sb strings.Builder
	d.writeHTML(id, &sb)
	return sb.String()
}

func (d *Document) writeHTML(id NodeID, sb *strings.Builder) {
	n := &d.Nodes[id]
	if n.Removed {
		return
	}
	switch n.Type {
	case DocumentNode:
		for c := n.FirstChild; c != NoNode; c = d.Nodes[c].NextSibling {
			d.writeHTML(c, sb)
		}
	case DoctypeNode:
		sb.WriteString("<!DOCTYPE ")
		if n.Data != "" {
			sb.WriteString(n.Data)
		} else {
			sb.WriteString("html")
		}
		sb.WriteByte('>')
	case CommentNode:
		sb.WriteString("<!--")
		sb.WriteString(n.Data)
		sb.WriteString("-->")
	case TextNode:
		sb.WriteString(n.Data)
	case ElementNode:
		tag := d.TagName(id)
		sb.WriteByte('<')
		sb.WriteString(tag)
		for _, a := range n.Attrs {
			sb.WriteByte(' ')
			sb.WriteString(a.Name)
			sb.WriteString(`="`)
			sb.WriteString(strings.ReplaceAll(a.Value, `"`, "&quot;"))
			sb.WriteByte('"')
		}
		sb.WriteByte('>')
		if IsVoidTag(n.Tag) {
			return
		}
		for c := n.FirstChild; c != NoNode; c = d.Nodes[c].NextSibling {
			d.writeHTML(c, sb)
		}
		sb.WriteString("</")
		sb.WriteString(tag)
		sb.WriteByte('>')
	}
}

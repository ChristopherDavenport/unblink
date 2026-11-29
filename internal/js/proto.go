package js

import (
	"strings"
	"unicode/utf16"

	"github.com/dop251/goja"
	"golang.org/x/net/html"
)

// This file builds the DOM prototype chain shared by every wrapped node, so the
// runtime exposes real Node/Element/HTMLElement/Text/Comment/DocumentFragment/
// Document constructors. Frameworks rely on `el instanceof HTMLElement`,
// `Object.getPrototypeOf(el)`, and patching `Element.prototype.*`; none of that
// works when each wrapper carries only own accessor properties.
//
// Every accessor/method lives once on a prototype and recovers its backing
// *html.Node from the receiver (`call.This`) via the objNode map, instead of
// closing over a per-instance node. `wrap` therefore allocates a bare object with
// the right prototype and no own properties — fewer descriptors per node than the
// old per-instance scheme.

// nodeOf recovers the *html.Node behind a receiver (`this`) for a prototype
// accessor/method. Returns nil if the receiver is not one of our wrappers.
func (b *bridge) nodeOf(this goja.Value) *html.Node {
	if this == nil || goja.IsUndefined(this) || goja.IsNull(this) {
		return nil
	}
	o := this.ToObject(b.vm)
	if o == nil {
		return nil
	}
	return b.objNode[o]
}

// --- prototype-targeted accessor/method helpers (node recovered from `this`) ---

func (b *bridge) protoGetter(proto *goja.Object, name string, get func(n *html.Node) goja.Value) {
	getter := b.vm.ToValue(func(call goja.FunctionCall) goja.Value {
		n := b.nodeOf(call.This)
		if n == nil {
			return goja.Undefined()
		}
		return get(n)
	})
	_ = proto.DefineAccessorProperty(name, getter, nil, goja.FLAG_FALSE, goja.FLAG_TRUE)
}

func (b *bridge) protoProp(proto *goja.Object, name string, get func(n *html.Node) goja.Value, set func(n *html.Node, v goja.Value)) {
	getter := b.vm.ToValue(func(call goja.FunctionCall) goja.Value {
		n := b.nodeOf(call.This)
		if n == nil {
			return goja.Undefined()
		}
		return get(n)
	})
	var setter goja.Value
	if set != nil {
		setter = b.vm.ToValue(func(call goja.FunctionCall) goja.Value {
			if n := b.nodeOf(call.This); n != nil {
				set(n, call.Argument(0))
			}
			return goja.Undefined()
		})
	}
	_ = proto.DefineAccessorProperty(name, getter, setter, goja.FLAG_FALSE, goja.FLAG_TRUE)
}

func (b *bridge) protoMethod(proto *goja.Object, name string, fn func(n *html.Node, call goja.FunctionCall) goja.Value) {
	_ = proto.Set(name, func(call goja.FunctionCall) goja.Value {
		n := b.nodeOf(call.This)
		if n == nil {
			return goja.Undefined()
		}
		return fn(n, call)
	})
}

// installPrototypes builds the prototype chain and registers the matching global
// constructors so instanceof works. Called once per bridge from install().
func (b *bridge) installPrototypes() {
	vm := b.vm

	b.protoEventTarget = vm.NewObject()
	b.protoNode = vm.CreateObject(b.protoEventTarget)
	b.protoElement = vm.CreateObject(b.protoNode)
	b.protoHTMLElement = vm.CreateObject(b.protoElement)
	b.protoCharacterData = vm.CreateObject(b.protoNode)
	b.protoText = vm.CreateObject(b.protoCharacterData)
	b.protoComment = vm.CreateObject(b.protoCharacterData)
	b.protoDocumentFragment = vm.CreateObject(b.protoNode)
	b.protoDocument = vm.CreateObject(b.protoNode)

	// ShadowRoot is a DocumentFragment (DOM Standard), not an Element.
	b.protoShadowRoot = vm.CreateObject(b.protoDocumentFragment)

	b.installCollections()
	b.installNodeProto()
	b.installElementProto()
	b.installHTMLElementProto()
	b.installCharacterDataProto()
	b.installGeometry()

	// Mixins, each installed on every interface the standard includes it in.
	b.installParentNode(b.protoElement, false)
	b.installParentNode(b.protoDocumentFragment, true) // ShadowRoot inherits it
	b.installParentNode(b.protoDocument, true)
	b.installChildNode(b.protoElement)
	b.installChildNode(b.protoCharacterData)
	b.installAttrNodes(b.protoElement)
	b.installInnerText(b.protoHTMLElement)
	b.installInnerHTML(b.protoShadowRoot)
	// Document also has the tag/class collections (Element defines its own).
	b.protoMethod(b.protoDocument, "getElementsByTagName", func(n *html.Node, call goja.FunctionCall) goja.Value {
		return b.htmlCollection(queryAll(n, call.Argument(0).String()))
	})
	b.protoMethod(b.protoDocument, "getElementsByClassName", func(n *html.Node, call goja.FunctionCall) goja.Value {
		return b.htmlCollection(queryAll(n, "."+call.Argument(0).String()))
	})

	// Global constructors. The .prototype/.constructor link is what `instanceof`
	// and `class X extends HTMLElement` consume; concrete construction behaviour
	// (custom-element upgrade) is layered on in customelements.go.
	b.defineCtor("EventTarget", b.protoEventTarget)
	nodeCtor := b.defineCtor("Node", b.protoNode)
	// Node's numeric constants live on both the interface object and the
	// prototype (Angular's sanitizer tests nodeType against Node.ELEMENT_NODE and
	// masks compareDocumentPosition with Node.DOCUMENT_POSITION_CONTAINED_BY).
	for name, val := range map[string]int{
		"ELEMENT_NODE": 1, "ATTRIBUTE_NODE": 2, "TEXT_NODE": 3, "CDATA_SECTION_NODE": 4,
		"PROCESSING_INSTRUCTION_NODE": 7, "COMMENT_NODE": 8, "DOCUMENT_NODE": 9,
		"DOCUMENT_TYPE_NODE": 10, "DOCUMENT_FRAGMENT_NODE": 11,
		"DOCUMENT_POSITION_DISCONNECTED": 1, "DOCUMENT_POSITION_PRECEDING": 2,
		"DOCUMENT_POSITION_FOLLOWING": 4, "DOCUMENT_POSITION_CONTAINS": 8,
		"DOCUMENT_POSITION_CONTAINED_BY": 16, "DOCUMENT_POSITION_IMPLEMENTATION_SPECIFIC": 32,
	} {
		_ = nodeCtor.Set(name, val)
		_ = b.protoNode.Set(name, val)
	}
	b.defineCtor("CharacterData", b.protoCharacterData)
	// new Text(data) / new Comment(data) / new DocumentFragment() construct real
	// nodes (lit-html and Solid build markers this way).
	b.defineNodeCtor("Text", b.protoText, func(call goja.ConstructorCall) *html.Node {
		return &html.Node{Type: html.TextNode, Data: ctorStringArg(call)}
	})
	b.defineNodeCtor("Comment", b.protoComment, func(call goja.ConstructorCall) *html.Node {
		return &html.Node{Type: html.CommentNode, Data: ctorStringArg(call)}
	})
	b.defineNodeCtor("DocumentFragment", b.protoDocumentFragment, func(goja.ConstructorCall) *html.Node {
		return &html.Node{Type: html.DocumentNode}
	})
	b.defineCtor("ShadowRoot", b.protoShadowRoot)
	b.defineCtor("Document", b.protoDocument)
	// HTMLDocument is the (legacy) subclass every HTML document is an instance of;
	// share the Document prototype so `document instanceof HTMLDocument` holds and code
	// that patches HTMLDocument.prototype (e.g. uBlock's vapi) resolves it.
	b.defineCtor("HTMLDocument", b.protoDocument)
	b.defineCtor("Element", b.protoElement)
	b.defineHTMLElementCtor()

	// Per-tag interfaces (HTMLDivElement, HTMLScriptElement, …) and SVGElement.
	b.installElementInterfaces()
	b.installXPath()
	b.installURLMembers()
	b.installSelect()
	b.installFormNamedAccess()
	b.installDOMGaps()

	for name, proto := range map[string]*goja.Object{
		"EventTarget": b.protoEventTarget, "Node": b.protoNode, "Element": b.protoElement,
		"HTMLElement": b.protoHTMLElement, "CharacterData": b.protoCharacterData,
		"Text": b.protoText, "Comment": b.protoComment,
		"DocumentFragment": b.protoDocumentFragment, "ShadowRoot": b.protoShadowRoot,
		"HTMLDocument": b.protoDocument,
	} {
		b.setToStringTag(proto, name)
	}
}

// connect runs the custom-element upgrade hook for a newly-inserted node. It is a
// no-op until Phase C installs the registry; defined here so the mutation helpers
// can call it unconditionally.
func (b *bridge) connect(n *html.Node) {
	b.upgradeTree(n)
	b.loadInsertedScript(n)
	b.loadInsertedStylesheet(n)
}

// defineCtor registers a native constructor global whose .prototype is proto.
// Constructing one yields a fresh object on that prototype (rarely used directly;
// present so instanceof and subclassing resolve).
func (b *bridge) defineCtor(name string, proto *goja.Object) *goja.Object {
	ctor := b.vm.ToValue(func(call goja.ConstructorCall) *goja.Object { return nil }).(*goja.Object)
	b.finishCtor(name, ctor, proto)
	return ctor
}

// finishCtor links ctor and proto and publishes ctor as the global `name`. The
// function's own `name` is set to the interface name: a native Go function
// otherwise reports its Go symbol, which page code reads through
// `el.constructor.name`.
func (b *bridge) finishCtor(name string, ctor, proto *goja.Object) {
	// (writable, configurable, enumerable)
	_ = ctor.DefineDataProperty("name", b.vm.ToValue(name), goja.FLAG_FALSE, goja.FLAG_TRUE, goja.FLAG_FALSE)
	_ = ctor.Set("prototype", proto)
	_ = proto.DefineDataProperty("constructor", ctor, goja.FLAG_TRUE, goja.FLAG_TRUE, goja.FLAG_FALSE)
	_ = b.vm.Set(name, ctor)
}

// defineNodeCtor registers a constructor that builds a real, detached node.
func (b *bridge) defineNodeCtor(name string, proto *goja.Object, mk func(goja.ConstructorCall) *html.Node) {
	ctor := b.vm.ToValue(func(call goja.ConstructorCall) *goja.Object {
		o, _ := b.wrap(mk(call)).(*goja.Object)
		return o
	}).(*goja.Object)
	b.finishCtor(name, ctor, proto)
}

// ctorStringArg is the optional DOMString argument of new Text()/new Comment().
func ctorStringArg(call goja.ConstructorCall) string {
	if a := call.Argument(0); a != nil && !goja.IsUndefined(a) {
		return a.String()
	}
	return ""
}

// protoFor selects the prototype for a node by type/role. The real document node
// (b.doc) never reaches here — wrap returns the dedicated document object.
func (b *bridge) protoFor(n *html.Node) *goja.Object {
	switch n.Type {
	case html.TextNode:
		return b.protoText
	case html.CommentNode:
		return b.protoComment
	case html.DocumentNode:
		return b.protoDocumentFragment // a synthetic fragment sentinel
	case html.DoctypeNode:
		return b.protoDocumentType
	case html.ElementNode:
		p := b.elementProto(n)
		b.reflectOnWrap(p)
		return p
	default:
		return b.protoNode
	}
}

// --- Node.prototype: members common to every node ---

func (b *bridge) installNodeProto() {
	vm := b.vm
	p := b.protoNode

	b.protoGetter(p, "nodeType", func(n *html.Node) goja.Value { return vm.ToValue(nodeType(n)) })
	b.protoGetter(p, "nodeName", func(n *html.Node) goja.Value { return vm.ToValue(nodeName(n)) })
	b.protoProp(p, "nodeValue",
		func(n *html.Node) goja.Value {
			if n.Type == html.TextNode || n.Type == html.CommentNode {
				return vm.ToValue(n.Data)
			}
			return goja.Null()
		},
		func(n *html.Node, v goja.Value) {
			if n.Type == html.TextNode || n.Type == html.CommentNode {
				n.Data = nullToEmptyString(v) // [LegacyNullToEmptyString]
				b.onMutate(mutationRecord{typ: "characterData", target: n})
			}
		})
	// textContent depends on the node kind (DOM Standard): a Text or Comment
	// reads and writes its own data; a Document is null and ignores writes;
	// everything else concatenates its descendant text and, on write, replaces
	// its children with one Text node. Angular's hydration looks for its SSR
	// marker with `comment.textContent`, and a text node updated through
	// textContent must change the text, not grow a child.
	b.protoProp(p, "textContent",
		func(n *html.Node) goja.Value {
			switch {
			case n.Type == html.TextNode || n.Type == html.CommentNode:
				return vm.ToValue(n.Data)
			case n.Type == html.DoctypeNode || n == b.doc:
				return goja.Null()
			}
			return vm.ToValue(textContent(n))
		},
		func(n *html.Node, v goja.Value) {
			switch {
			case n.Type == html.TextNode || n.Type == html.CommentNode:
				n.Data = nullToEmptyString(v)
				b.onMutate(mutationRecord{typ: "characterData", target: n})
				return
			case n.Type == html.DoctypeNode || n == b.doc:
				return
			}
			if text := nullToEmptyString(v); text == "" {
				for n.FirstChild != nil { // the empty string leaves no Text node behind
					n.RemoveChild(n.FirstChild)
				}
			} else {
				setTextContent(n, text)
			}
			b.onMutate(mutationRecord{typ: "childList", target: n})
		})

	b.protoGetter(p, "parentNode", func(n *html.Node) goja.Value { return b.wrap(n.Parent) })
	b.protoGetter(p, "parentElement", func(n *html.Node) goja.Value {
		if n.Parent != nil && n.Parent.Type == html.ElementNode {
			return b.wrap(n.Parent)
		}
		return goja.Null()
	})
	b.protoGetter(p, "ownerDocument", func(n *html.Node) goja.Value {
		if n == b.doc {
			return goja.Null()
		}
		return b.documentObj
	})
	b.protoGetter(p, "isConnected", func(n *html.Node) goja.Value { return vm.ToValue(b.isConnected(n)) })
	// baseURI is the document base URL (the <base href> when there is one), the
	// same for every node of this single-document engine.
	b.protoGetter(p, "baseURI", func(*html.Node) goja.Value {
		if u := b.docBaseNow(); u != nil {
			return vm.ToValue(u.String())
		}
		return vm.ToValue("about:blank")
	})
	b.protoMethod(p, "getRootNode", func(n *html.Node, call goja.FunctionCall) goja.Value {
		composed := false
		if opts := call.Argument(0); opts != nil && !goja.IsUndefined(opts) && !goja.IsNull(opts) {
			if oo := opts.ToObject(vm); oo != nil {
				composed = boolProp(oo, "composed")
			}
		}
		// Climb to the top of n's tree; if that is a shadow-root backing node, either
		// return its ShadowRoot (getRootNode) or cross to the host and keep climbing
		// (getRootNode({composed:true})). A host itself lives in the light tree, so its
		// root is the document — matching the spec (not its own shadow root).
		cur := n
		for {
			root := cur
			for root.Parent != nil {
				root = root.Parent
			}
			host, ok := b.shadowHostOf[root]
			if !ok {
				return b.documentObj
			}
			if composed {
				cur = host
				continue
			}
			if sr := b.shadowRoots[host]; sr != nil {
				return sr
			}
			return b.documentObj
		}
	})
	b.protoGetter(p, "firstChild", func(n *html.Node) goja.Value { return b.wrap(n.FirstChild) })
	b.protoGetter(p, "lastChild", func(n *html.Node) goja.Value { return b.wrap(n.LastChild) })
	b.protoGetter(p, "nextSibling", func(n *html.Node) goja.Value { return b.wrap(n.NextSibling) })
	b.protoGetter(p, "previousSibling", func(n *html.Node) goja.Value { return b.wrap(n.PrevSibling) })
	b.protoGetter(p, "childNodes", func(n *html.Node) goja.Value { return b.nodeList(childNodes(n)) })

	b.protoMethod(p, "appendChild", func(n *html.Node, call goja.FunctionCall) goja.Value {
		child := b.unwrap(call.Argument(0))
		if child != nil {
			b.insert(n, child, nil)
		}
		return call.Argument(0)
	})
	b.protoMethod(p, "removeChild", func(n *html.Node, call goja.FunctionCall) goja.Value {
		child := b.unwrap(call.Argument(0))
		if child != nil && child.Parent == n {
			removed := []*html.Node{child}
			n.RemoveChild(child)
			b.onMutate(mutationRecord{typ: "childList", target: n, removed: removed})
		}
		return call.Argument(0)
	})
	b.protoMethod(p, "insertBefore", func(n *html.Node, call goja.FunctionCall) goja.Value {
		newNode := b.unwrap(call.Argument(0))
		ref := b.unwrap(call.Argument(1))
		if newNode != nil {
			if ref != nil && ref.Parent == n {
				b.insert(n, newNode, ref)
			} else {
				b.insert(n, newNode, nil)
			}
		}
		return call.Argument(0)
	})
	b.protoMethod(p, "replaceChild", func(n *html.Node, call goja.FunctionCall) goja.Value {
		newNode := b.unwrap(call.Argument(0))
		oldNode := b.unwrap(call.Argument(1))
		if newNode != nil && oldNode != nil && oldNode.Parent == n {
			b.insert(n, newNode, oldNode)
			n.RemoveChild(oldNode)
			b.onMutate(mutationRecord{typ: "childList", target: n, removed: []*html.Node{oldNode}})
		}
		return call.Argument(1)
	})
	b.protoMethod(p, "cloneNode", func(n *html.Node, call goja.FunctionCall) goja.Value {
		deep := call.Argument(0).ToBoolean()
		if b.inTemplateContent(n) {
			return b.wrap(b.cloneTree(n, deep)) // inert: no browsing context, no upgrade
		}
		return b.wrap(b.cloneUpgraded(n, deep))
	})
	b.protoMethod(p, "contains", func(n *html.Node, call goja.FunctionCall) goja.Value {
		other := b.unwrap(call.Argument(0))
		return vm.ToValue(contains(n, other))
	})
	b.protoMethod(p, "isSameNode", func(n *html.Node, call goja.FunctionCall) goja.Value {
		return vm.ToValue(b.unwrap(call.Argument(0)) == n)
	})
	b.protoMethod(p, "isEqualNode", func(n *html.Node, call goja.FunctionCall) goja.Value {
		other := b.unwrap(call.Argument(0))
		return vm.ToValue(other != nil && equalNodes(n, other))
	})
	b.protoMethod(p, "compareDocumentPosition", func(n *html.Node, call goja.FunctionCall) goja.Value {
		other := b.unwrap(call.Argument(0))
		switch {
		case other == nil || other == n:
			return vm.ToValue(0)
		case contains(n, other):
			return vm.ToValue(16 | 4) // CONTAINED_BY | FOLLOWING
		case contains(other, n):
			return vm.ToValue(8 | 2) // CONTAINS | PRECEDING
		case treeRoot(n) != treeRoot(other):
			return vm.ToValue(1 | 32 | 2) // DISCONNECTED | IMPLEMENTATION_SPECIFIC | PRECEDING
		case firstInTreeOrder(treeRoot(n), n, other) == n:
			return vm.ToValue(4) // FOLLOWING (other comes after n)
		default:
			return vm.ToValue(2) // PRECEDING
		}
	})
	b.protoMethod(p, "hasChildNodes", func(n *html.Node, _ goja.FunctionCall) goja.Value {
		return vm.ToValue(n.FirstChild != nil)
	})

	b.protoMethod(p, "addEventListener", func(n *html.Node, call goja.FunctionCall) goja.Value {
		b.nodeAddListener(n, call)
		return goja.Undefined()
	})
	b.protoMethod(p, "removeEventListener", func(n *html.Node, call goja.FunctionCall) goja.Value {
		b.nodeRemoveListener(n, call)
		return goja.Undefined()
	})
	b.protoMethod(p, "dispatchEvent", func(n *html.Node, call goja.FunctionCall) goja.Value {
		return vm.ToValue(b.dispatchUserEvent(call.Argument(0), call.This, func(ev *domEvent) bool {
			return b.dispatchOnNode(n, ev)
		}))
	})
}

// contentHolder is the node whose children are n's markup: n itself, except for
// a <template> whose content fragment has been handed out (templateContent moves
// the children there), where it is that fragment.
func (b *bridge) contentHolder(n *html.Node) *html.Node {
	if n.Type == html.ElementNode && n.Data == "template" {
		if o, ok := b.templateContentCache[n]; ok {
			if frag := b.unwrap(o); frag != nil {
				return frag
			}
		}
	}
	return n
}

// installInnerHTML adds the innerHTML accessor (Element and ShadowRoot).
func (b *bridge) installInnerHTML(p *goja.Object) {
	vm := b.vm
	b.protoProp(p, "innerHTML",
		func(n *html.Node) goja.Value { return vm.ToValue(b.innerHTMLOf(b.contentHolder(n))) },
		func(n *html.Node, v goja.Value) {
			if holder := b.contentHolder(n); holder != n {
				// A <template>'s markup lives in its content fragment once that
				// has been handed out; parse as the template's own children would
				// be, then move the result there.
				setInnerHTML(n, v.String())
				b.markScriptsStarted(n)
				for holder.FirstChild != nil {
					holder.RemoveChild(holder.FirstChild)
				}
				for n.FirstChild != nil {
					c := n.FirstChild
					n.RemoveChild(c)
					holder.AppendChild(c)
				}
				b.sealTemplates(holder)
				b.onMutate(mutationRecord{typ: "childList", target: n})
				return
			}
			setInnerHTML(n, v.String())
			b.sealTemplates(n)
			b.markScriptsStarted(n)
			// Parsed-in custom elements upgrade like inserted ones — when the
			// markup lands in a connected tree (a shadow root's included); a
			// detached parent's or a <template>'s stays inert until inserted.
			if n.Data != "template" && b.isConnected(n) {
				for _, c := range childNodes(n) { // a constructor may edit the list
					b.upgradeTree(c)
				}
			}
			b.onMutate(mutationRecord{typ: "childList", target: n})
		})
}

// --- Element.prototype: element-only members ---

func (b *bridge) installElementProto() {
	vm := b.vm
	p := b.protoElement

	// tagName is uppercased for HTML elements only; SVG/MathML names keep their case.
	b.protoGetter(p, "tagName", func(n *html.Node) goja.Value {
		if n.Namespace != "" {
			return vm.ToValue(n.Data)
		}
		return vm.ToValue(strings.ToUpper(n.Data))
	})
	b.protoGetter(p, "localName", func(n *html.Node) goja.Value { return vm.ToValue(n.Data) })
	// namespaceURI is the reverse of namespaceFor (label -> URI); default HTML.
	// prefix is always null — unblink parses no namespace-prefixed foreign markup.
	b.protoGetter(p, "namespaceURI", func(n *html.Node) goja.Value { return vm.ToValue(namespaceURIFor(n.Namespace)) })
	b.protoGetter(p, "prefix", func(n *html.Node) goja.Value { return goja.Null() })

	b.protoProp(p, "id",
		func(n *html.Node) goja.Value { return vm.ToValue(getAttr(n, "id")) },
		func(n *html.Node, v goja.Value) { b.setAttrMut(n, "id", v.String()) })
	b.protoProp(p, "className",
		func(n *html.Node) goja.Value { return vm.ToValue(getAttr(n, "class")) },
		func(n *html.Node, v goja.Value) { b.setAttrMut(n, "class", v.String()) })

	b.installInnerHTML(p)
	b.protoProp(p, "outerHTML",
		func(n *html.Node) goja.Value { return vm.ToValue(b.outerHTMLOf(n)) },
		func(n *html.Node, v goja.Value) { b.setOuterHTML(n, nullToEmptyString(v)) })

	b.protoGetter(p, "children", func(n *html.Node) goja.Value { return b.htmlCollection(childElements(n)) })
	b.protoGetter(p, "firstElementChild", func(n *html.Node) goja.Value {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.ElementNode {
				return b.wrap(c)
			}
		}
		return goja.Null()
	})
	b.protoGetter(p, "lastElementChild", func(n *html.Node) goja.Value {
		for c := n.LastChild; c != nil; c = c.PrevSibling {
			if c.Type == html.ElementNode {
				return b.wrap(c)
			}
		}
		return goja.Null()
	})
	b.protoGetter(p, "childElementCount", func(n *html.Node) goja.Value { return vm.ToValue(len(childElements(n))) })
	b.protoGetter(p, "nextElementSibling", func(n *html.Node) goja.Value { return b.wrap(nextElement(n)) })
	b.protoGetter(p, "previousElementSibling", func(n *html.Node) goja.Value { return b.wrap(prevElement(n)) })

	b.protoMethod(p, "getAttribute", func(n *html.Node, call goja.FunctionCall) goja.Value {
		if !hasAttr(n, call.Argument(0).String()) {
			return goja.Null()
		}
		return vm.ToValue(getAttr(n, call.Argument(0).String()))
	})
	b.protoMethod(p, "setAttribute", func(n *html.Node, call goja.FunctionCall) goja.Value {
		b.setAttrMut(n, call.Argument(0).String(), call.Argument(1).String())
		return goja.Undefined()
	})
	b.protoMethod(p, "removeAttribute", func(n *html.Node, call goja.FunctionCall) goja.Value {
		key := call.Argument(0).String()
		had := hasAttr(n, key)
		removeAttr(n, key)
		if had && len(key) > 2 && key[0] == 'o' && key[1] == 'n' {
			b.handlerAttrRemoved(n, key[2:])
		}
		if had {
			b.onMutate(mutationRecord{typ: "attributes", target: n, attr: key})
		}
		return goja.Undefined()
	})
	b.protoMethod(p, "hasAttribute", func(n *html.Node, call goja.FunctionCall) goja.Value {
		return vm.ToValue(hasAttr(n, call.Argument(0).String()))
	})
	// The namespaced forms (attrns.go). Ember's renderer sets SVG icons'
	// xlink:href through setAttributeNS; without it the first render threw.
	b.protoMethod(p, "getAttributeNS", func(n *html.Node, call goja.FunctionCall) goja.Value {
		i := attrIndexNS(n, nsArg(call.Argument(0)), call.Argument(1).String())
		if i < 0 {
			return goja.Null()
		}
		return vm.ToValue(n.Attr[i].Val)
	})
	b.protoMethod(p, "hasAttributeNS", func(n *html.Node, call goja.FunctionCall) goja.Value {
		return vm.ToValue(attrIndexNS(n, nsArg(call.Argument(0)), call.Argument(1).String()) >= 0)
	})
	b.protoMethod(p, "setAttributeNS", func(n *html.Node, call goja.FunctionCall) goja.Value {
		b.setAttrNS(n, nsArg(call.Argument(0)), call.Argument(1).String(), call.Argument(2).String())
		return goja.Undefined()
	})
	b.protoMethod(p, "removeAttributeNS", func(n *html.Node, call goja.FunctionCall) goja.Value {
		b.removeAttrNS(n, nsArg(call.Argument(0)), call.Argument(1).String())
		return goja.Undefined()
	})
	b.protoMethod(p, "hasAttributes", func(n *html.Node, _ goja.FunctionCall) goja.Value {
		return vm.ToValue(len(n.Attr) > 0)
	})
	b.protoMethod(p, "getAttributeNames", func(n *html.Node, _ goja.FunctionCall) goja.Value {
		names := make([]interface{}, len(n.Attr))
		for i, a := range n.Attr {
			names[i] = a.Key
		}
		return vm.NewArray(names...)
	})
	b.protoMethod(p, "toggleAttribute", func(n *html.Node, call goja.FunctionCall) goja.Value {
		name := call.Argument(0).String()
		on := !hasAttr(n, name)
		if len(call.Arguments) > 1 {
			on = call.Argument(1).ToBoolean()
		}
		if on {
			b.setAttrMut(n, name, "")
		} else if hasAttr(n, name) {
			removeAttr(n, name)
			b.onMutate(mutationRecord{typ: "attributes", target: n, attr: name})
		}
		return vm.ToValue(on)
	})
	b.protoGetter(p, "attributes", func(n *html.Node) goja.Value { return b.namedNodeMap(n) })
	b.protoMethod(p, "querySelector", func(n *html.Node, call goja.FunctionCall) goja.Value {
		return b.wrap(b.pageQuery(n, call.Argument(0).String()))
	})
	b.protoMethod(p, "querySelectorAll", func(n *html.Node, call goja.FunctionCall) goja.Value {
		return b.nodeList(b.pageQueryAll(n, call.Argument(0).String()))
	})
	b.protoMethod(p, "getElementsByTagName", func(n *html.Node, call goja.FunctionCall) goja.Value {
		return b.htmlCollection(queryAll(n, call.Argument(0).String()))
	})
	b.protoMethod(p, "getElementsByClassName", func(n *html.Node, call goja.FunctionCall) goja.Value {
		return b.htmlCollection(queryAll(n, "."+call.Argument(0).String()))
	})
	b.protoMethod(p, "matches", func(n *html.Node, call goja.FunctionCall) goja.Value {
		return vm.ToValue(b.pageClosest(n, call.Argument(0).String(), true) != nil)
	})
	b.protoMethod(p, "closest", func(n *html.Node, call goja.FunctionCall) goja.Value {
		return b.wrap(b.pageClosest(n, call.Argument(0).String(), false))
	})

	b.protoMethod(p, "insertAdjacentHTML", func(n *html.Node, call goja.FunctionCall) goja.Value {
		b.insertAdjacentHTML(n, call.Argument(0).String(), call.Argument(1).String())
		return goja.Undefined()
	})
	b.protoMethod(p, "insertAdjacentElement", func(n *html.Node, call goja.FunctionCall) goja.Value {
		el := b.unwrap(call.Argument(1))
		if el != nil {
			b.insertAdjacentNode(n, call.Argument(0).String(), el)
		}
		return call.Argument(1)
	})

	// insertAdjacentText inserts data as a Text node. An unknown position is a
	// SyntaxError, as the DOM Standard's "insert adjacent" steps require.
	b.protoMethod(p, "insertAdjacentText", func(n *html.Node, call goja.FunctionCall) goja.Value {
		position := call.Argument(0).String()
		switch strings.ToLower(position) {
		case "beforebegin", "afterbegin", "beforeend", "afterend":
		default:
			b.throwDOMException("SyntaxError", "The value provided ('"+position+"') is not one of 'beforebegin', 'afterbegin', 'beforeend', or 'afterend'.")
		}
		b.insertAdjacentNode(n, position, &html.Node{Type: html.TextNode, Data: call.Argument(1).String()})
		return goja.Undefined()
	})

	b.protoGetter(p, "classList", func(n *html.Node) goja.Value { return b.classListFor(n) })

	// Pointer-capture no-op stubs. There is no layout engine, but press-based
	// widgets (react-aria's usePress) call setPointerCapture(e.pointerId) inside
	// their pointerdown handler — without these the call throws, aborting
	// press setup.
	b.protoMethod(p, "setPointerCapture", func(n *html.Node, _ goja.FunctionCall) goja.Value { return goja.Undefined() })
	b.protoMethod(p, "releasePointerCapture", func(n *html.Node, _ goja.FunctionCall) goja.Value { return goja.Undefined() })
	b.protoMethod(p, "hasPointerCapture", func(n *html.Node, _ goja.FunctionCall) goja.Value { return b.vm.ToValue(false) })
}

// isFocusable reports whether n can receive focus (roughly the natively-focusable
// elements plus anything with a tabindex or editable host).
func isFocusable(n *html.Node) bool {
	if n == nil || n.Type != html.ElementNode {
		return false
	}
	switch n.Data {
	case "a", "area":
		return hasAttr(n, "href")
	case "button", "select", "textarea":
		return true
	case "input":
		return getAttr(n, "type") != "hidden"
	}
	if hasAttr(n, "tabindex") {
		return true
	}
	if hasAttr(n, "contenteditable") {
		v := getAttr(n, "contenteditable")
		return v == "" || v == "true"
	}
	return false
}

// focusableTarget returns the nearest focusable element at or above n (browsers
// move focus to the closest focusable ancestor on mousedown), or nil if none.
func focusableTarget(n *html.Node) *html.Node {
	for cur := n; cur != nil; cur = cur.Parent {
		if isFocusable(cur) {
			return cur
		}
	}
	return nil
}

// --- HTMLElement.prototype: HTML-specific members ---

func (b *bridge) installHTMLElementProto() {
	vm := b.vm
	p := b.protoHTMLElement

	// Form submission: <form>.elements (its controls) and submit()/requestSubmit()
	// (which navigate — recorded in pendingNav — since a render never re-fetches).
	// A JS bot-check interstitial that submits itself on DOMContentLoaded lands here.
	b.protoGetter(p, "elements", func(n *html.Node) goja.Value {
		if n.Data != "form" {
			return goja.Undefined()
		}
		return b.formControlsCollection(n)
	})
	b.protoMethod(p, "submit", func(n *html.Node, _ goja.FunctionCall) goja.Value {
		b.submitForm(n, false)
		return goja.Undefined()
	})
	b.protoMethod(p, "requestSubmit", func(n *html.Node, call goja.FunctionCall) goja.Value {
		b.submitFormBy(n, b.requestSubmitter(n, call.Argument(0)), true)
		return goja.Undefined()
	})
	b.protoMethod(p, "reset", func(n *html.Node, _ goja.FunctionCall) goja.Value {
		b.resetForm(n)
		return goja.Undefined()
	})

	// Minimal form-control state so handlers can read/write what was typed.
	b.protoProp(p, "value",
		func(n *html.Node) goja.Value {
			if n.Data == "textarea" {
				return vm.ToValue(textContent(n))
			}
			return vm.ToValue(getAttr(n, "value"))
		},
		func(n *html.Node, v goja.Value) {
			delete(b.textSelections, n) // a script's value write puts the caret at the new end
			b.setControlValue(n, v.String())
		})
	b.protoProp(p, "checked",
		func(n *html.Node) goja.Value { return vm.ToValue(hasAttr(n, "checked")) },
		func(n *html.Node, v goja.Value) { b.setChecked(n, v.ToBoolean()) })

	b.protoGetter(p, "dataset", func(n *html.Node) goja.Value { return b.datasetFor(n) })
	b.protoGetter(p, "style", func(n *html.Node) goja.Value { return b.styleFor(n) })

	b.protoMethod(p, "click", func(n *html.Node, call goja.FunctionCall) goja.Value {
		if controlDisabled(n) && isFormControlTag(n) {
			return goja.Undefined() // click() on a disabled control does nothing
		}
		b.clickActivate(n, func() bool { return b.dispatchOnNode(n, b.newEvent("click", true, true, call.This)) })
		return goja.Undefined()
	})
	b.protoMethod(p, "focus", func(n *html.Node, _ goja.FunctionCall) goja.Value { b.focusNode(n); return goja.Undefined() })
	b.protoMethod(p, "blur", func(n *html.Node, _ goja.FunctionCall) goja.Value { b.blurNode(n); return goja.Undefined() })

	// Flat Shadow DOM + <template>.content (Phase C).
	b.protoMethod(p, "attachShadow", func(n *html.Node, call goja.FunctionCall) goja.Value {
		return b.attachShadow(n, call.Argument(0))
	})
	b.protoGetter(p, "shadowRoot", func(n *html.Node) goja.Value {
		if sr, ok := b.shadowRoots[n]; ok {
			// A closed root is hidden from page JS (browser-faithful feature detection),
			// but its content is still composed into extraction output (mission: see
			// everything) — the compose pass iterates b.shadowRoots regardless of mode.
			if m := sr.Get("mode"); m != nil && m.String() == "closed" {
				return goja.Null()
			}
			return sr
		}
		return goja.Null()
	})
	b.protoGetter(p, "content", func(n *html.Node) goja.Value {
		if n.Data == "template" {
			return b.templateContent(n)
		}
		return goja.Undefined()
	})

	// <slot> API (Phase 23). Distribution itself is computed by the compose pass; these
	// expose it to component code. assignedNodes/assignedElements resolve the slot's host
	// across the shadow boundary and return the host's light children for this slot name.
	b.protoProp(p, "slot",
		func(n *html.Node) goja.Value { return vm.ToValue(getAttr(n, "slot")) },
		func(n *html.Node, v goja.Value) { b.setAttrMut(n, "slot", v.String()) })
	b.protoMethod(p, "assignedNodes", func(n *html.Node, call goja.FunctionCall) goja.Value {
		return b.slotAssigned(n, call.Argument(0), false)
	})
	b.protoMethod(p, "assignedElements", func(n *html.Node, call goja.FunctionCall) goja.Value {
		return b.slotAssigned(n, call.Argument(0), true)
	})
}

// --- Lenient geometry (Phase B): honest constant stubs, never computes layout ---

// zeroRect returns a fresh DOMRect-shaped object with every dimension 0. There is
// no layout engine; this only keeps framework geometry probes from throwing.
func (b *bridge) zeroRect() goja.Value {
	o := b.vm.NewObject()
	for _, k := range []string{"x", "y", "top", "left", "right", "bottom", "width", "height"} {
		_ = o.Set(k, 0)
	}
	_ = o.Set("toJSON", func(goja.FunctionCall) goja.Value { return o })
	return o
}

// Viewport is the one truthful geometry constant (Phase 21): a 1280x720 desktop
// viewport, the same values the prelude installs as innerWidth/innerHeight.
const (
	viewportWidth  = 1280
	viewportHeight = 720
)

// isViewportRoot reports whether n is the live document's <html> or <body>: the
// two elements whose box IS the viewport in a browser. They take the constant
// viewport rect instead of zeros so the root agrees with innerWidth/innerHeight
// and matchMedia. This is not layout: no other element has a size. Code that
// climbs ancestors until it finds a box with height (a scroll-spy, a sticky
// header) terminates at the root as it does in a browser instead of walking off
// the top of the tree into `document`.
func (b *bridge) isViewportRoot(n *html.Node) bool {
	if n == nil || n.Type != html.ElementNode || (n.Data != "html" && n.Data != "body") {
		return false
	}
	if n.Data == "html" {
		return n.Parent == b.doc
	}
	return n.Parent != nil && n.Parent.Data == "html" && n.Parent.Parent == b.doc
}

// viewportRect returns the DOMRect of the constant viewport.
func (b *bridge) viewportRect() goja.Value {
	o := b.vm.NewObject()
	for _, k := range []string{"x", "y", "top", "left"} {
		_ = o.Set(k, 0)
	}
	_ = o.Set("right", viewportWidth)
	_ = o.Set("width", viewportWidth)
	_ = o.Set("bottom", viewportHeight)
	_ = o.Set("height", viewportHeight)
	_ = o.Set("toJSON", func(goja.FunctionCall) goja.Value { return o })
	return o
}

// installGeometry adds the read-only geometry surface to Element/HTMLElement,
// over the nominal model (geometry.go, ADR 0024): <html>/<body> are the
// constant 1280x720 viewport, any other element that would be rendered is a
// viewport-wide block of no height, and one that would not has an empty box.
// Offsets are zero.
func (b *bridge) installGeometry() {
	vm := b.vm
	el := b.protoElement
	he := b.protoHTMLElement

	b.protoMethod(el, "getBoundingClientRect", func(n *html.Node, _ goja.FunctionCall) goja.Value {
		return b.rectFor(n)
	})
	b.protoMethod(el, "getClientRects", func(n *html.Node, _ goja.FunctionCall) goja.Value {
		if b.isViewportRoot(n) || b.hasBox(n) {
			return vm.NewArray(b.rectFor(n))
		}
		return vm.NewArray()
	})
	// Bringing an element into view needs its position, which there is none of.
	for _, name := range []string{"scrollIntoView", "scrollIntoViewIfNeeded"} {
		b.protoMethod(el, name, func(_ *html.Node, _ goja.FunctionCall) goja.Value { return goja.Undefined() })
	}
	b.installElementScroll(el, he)

	// {root, other rendered element}; an element without a box reads 0.
	for name, dim := range map[string][2]int{
		"offsetWidth": {viewportWidth, viewportWidth}, "offsetHeight": {viewportHeight, nominalBoxHeight},
		"clientWidth": {viewportWidth, viewportWidth}, "clientHeight": {viewportHeight, nominalBoxHeight},
		"scrollWidth": {viewportWidth, viewportWidth}, "scrollHeight": {viewportHeight, nominalBoxHeight},
		"offsetTop": {}, "offsetLeft": {}, "clientTop": {}, "clientLeft": {},
	} {
		dim := dim
		b.protoGetter(he, name, func(n *html.Node) goja.Value {
			switch {
			case b.isViewportRoot(n):
				return vm.ToValue(dim[0])
			case b.hasBox(n):
				return vm.ToValue(dim[1])
			}
			return vm.ToValue(0)
		})
	}
	// The body is every rendered element's offsetParent, as for an element
	// with no positioned ancestor; <html>, <body> and an element without a box
	// have none.
	b.protoGetter(he, "offsetParent", func(n *html.Node) goja.Value {
		if b.isViewportRoot(n) || !b.hasBox(n) {
			return goja.Null()
		}
		return b.wrap(findTag(b.doc, "body"))
	})
}

// --- CharacterData.prototype: Text/Comment members ---

func (b *bridge) installCharacterDataProto() {
	vm := b.vm
	p := b.protoCharacterData
	b.protoProp(p, "data",
		func(n *html.Node) goja.Value { return vm.ToValue(n.Data) },
		func(n *html.Node, v goja.Value) {
			n.Data = nullToEmptyString(v) // [LegacyNullToEmptyString]
			b.onMutate(mutationRecord{typ: "characterData", target: n})
		})
	// length and all offsets are UTF-16 code units (JS string semantics), not Go's
	// UTF-8 bytes — so a non-ASCII CharacterData reports and edits correctly.
	b.protoGetter(p, "length", func(n *html.Node) goja.Value { return vm.ToValue(len(utf16.Encode([]rune(n.Data)))) })
	b.protoMethod(p, "substringData", func(n *html.Node, call goja.FunctionCall) goja.Value {
		u := utf16.Encode([]rune(n.Data))
		off, cnt := int(call.Argument(0).ToInteger()), int(call.Argument(1).ToInteger())
		if off < 0 || off > len(u) {
			b.throwDOMException("IndexSizeError", "The offset is out of bounds.")
		}
		if cnt < 0 || off+cnt > len(u) {
			cnt = len(u) - off
		}
		return vm.ToValue(string(utf16.Decode(u[off : off+cnt])))
	})
	b.protoMethod(p, "appendData", func(n *html.Node, call goja.FunctionCall) goja.Value {
		n.Data += call.Argument(0).String()
		b.onMutate(mutationRecord{typ: "characterData", target: n})
		return goja.Undefined()
	})
	b.protoMethod(p, "insertData", func(n *html.Node, call goja.FunctionCall) goja.Value {
		b.charDataReplace(n, int(call.Argument(0).ToInteger()), 0, call.Argument(1).String())
		return goja.Undefined()
	})
	b.protoMethod(p, "deleteData", func(n *html.Node, call goja.FunctionCall) goja.Value {
		b.charDataReplace(n, int(call.Argument(0).ToInteger()), int(call.Argument(1).ToInteger()), "")
		return goja.Undefined()
	})
	b.protoMethod(p, "replaceData", func(n *html.Node, call goja.FunctionCall) goja.Value {
		b.charDataReplace(n, int(call.Argument(0).ToInteger()), int(call.Argument(1).ToInteger()), call.Argument(2).String())
		return goja.Undefined()
	})
}

// charDataReplace implements the CharacterData "replace data" primitive over UTF-16
// code units, throwing IndexSizeError when offset is past the end (a negative count,
// or one running past the end, deletes to the end — matching the spec's clamp).
func (b *bridge) charDataReplace(n *html.Node, offset, count int, data string) {
	u := utf16.Encode([]rune(n.Data))
	if offset < 0 || offset > len(u) {
		b.throwDOMException("IndexSizeError", "The offset is out of bounds.")
	}
	if count < 0 || offset+count > len(u) {
		count = len(u) - offset
	}
	out := make([]uint16, 0, len(u)-count+len(data))
	out = append(out, u[:offset]...)
	out = append(out, utf16.Encode([]rune(data))...)
	out = append(out, u[offset+count:]...)
	n.Data = string(utf16.Decode(out))
	b.onMutate(mutationRecord{typ: "characterData", target: n})
}

// nullToEmptyString applies WebIDL [LegacyNullToEmptyString]: JS null coerces to ""
// (not "null"); undefined and other values stringify normally.
func nullToEmptyString(v goja.Value) string {
	if goja.IsNull(v) {
		return ""
	}
	return v.String()
}

// equalNodes implements the DOM Standard's "node A equals node B": same node
// type; for elements the same namespace, local name and attribute set (order
// does not matter); for text, comments and doctypes the same data; and the same
// number of children, each equal to its counterpart.
func equalNodes(a, b *html.Node) bool {
	if a.Type != b.Type {
		return false
	}
	switch a.Type {
	case html.ElementNode:
		if a.Data != b.Data || a.Namespace != b.Namespace || len(a.Attr) != len(b.Attr) {
			return false
		}
		for _, x := range a.Attr {
			found := false
			for _, y := range b.Attr {
				if x.Namespace == y.Namespace && x.Key == y.Key {
					found = x.Val == y.Val
					break
				}
			}
			if !found {
				return false
			}
		}
	case html.TextNode, html.CommentNode, html.DoctypeNode:
		if a.Data != b.Data {
			return false
		}
	}
	ca, cb := a.FirstChild, b.FirstChild
	for ca != nil && cb != nil {
		if !equalNodes(ca, cb) {
			return false
		}
		ca, cb = ca.NextSibling, cb.NextSibling
	}
	return ca == nil && cb == nil
}

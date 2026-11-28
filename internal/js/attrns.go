package js

import (
	"strings"

	"github.com/dop251/goja"
	"golang.org/x/net/html"
)

// The namespaced attribute methods (getAttributeNS, hasAttributeNS,
// setAttributeNS, removeAttributeNS) over the plain html.Attribute list.
//
// The tree has no namespace URI per attribute: the parser records foreign
// attributes as a prefix (Namespace "xlink", Key "href"), and a script's
// attribute is stored under its qualified name ("xlink:href"), which is what
// serialisation and extraction read. So the URI is recovered from the prefix
// for the three prefixes HTML fixes (xlink, xml, xmlns), and an attribute with
// any other prefix, or none, is matched on its local name alone. That leaves
// two attributes with the same local name in two unknown namespaces
// indistinguishable, which no page in the corpus does.

const (
	xlinkNS = "http://www.w3.org/1999/xlink"
	xmlNS   = "http://www.w3.org/XML/1998/namespace"
	xmlnsNS = "http://www.w3.org/2000/xmlns/"
)

var (
	attrPrefixNS = map[string]string{"xlink": xlinkNS, "xml": xmlNS, "xmlns": xmlnsNS}
	prefixOfNS   = map[string]string{xlinkNS: "xlink", xmlNS: "xml", xmlnsNS: "xmlns"}
)

// nsArg reads a namespace argument: null, undefined and "" all mean no
// namespace.
func nsArg(v goja.Value) string {
	if v == nil || goja.IsNull(v) || goja.IsUndefined(v) {
		return ""
	}
	return v.String()
}

// attrIndexNS returns the index of n's attribute in namespace ns with the
// given local name, or -1.
func attrIndexNS(n *html.Node, ns, local string) int {
	for i, a := range n.Attr {
		if a.Namespace != "" { // a foreign attribute as the parser recorded it
			if a.Key == local && attrPrefixNS[a.Namespace] == ns {
				return i
			}
			continue
		}
		prefix, name, ok := strings.Cut(a.Key, ":")
		if !ok {
			// An unprefixed name: no namespace, or one the tree did not keep.
			// Only the xmlns attribute itself is unprefixed in a fixed one.
			_, fixed := prefixOfNS[ns]
			if a.Key == local && (!fixed || ns == xmlnsNS && local == "xmlns") {
				return i
			}
			continue
		}
		if name != local {
			continue
		}
		if uri, known := attrPrefixNS[prefix]; known {
			if uri == ns {
				return i
			}
		} else if ns != "" {
			return i
		}
	}
	return -1
}

// qualifiedAttrName is the name an attribute serialises under.
func qualifiedAttrName(a html.Attribute) string {
	if a.Namespace != "" {
		return a.Namespace + ":" + a.Key
	}
	return a.Key
}

// setAttrNS implements setAttributeNS: an existing attribute with the same
// namespace and local name keeps its prefix and takes the new value; otherwise
// the attribute is added under its qualified name.
func (b *bridge) setAttrNS(n *html.Node, ns, qname, val string) {
	local := qname
	if _, l, ok := strings.Cut(qname, ":"); ok {
		local = l
	}
	i := attrIndexNS(n, ns, local)
	if i < 0 {
		b.setAttrMut(n, qname, val)
		return
	}
	if n.Attr[i].Namespace == "" {
		b.setAttrMut(n, n.Attr[i].Key, val)
		return
	}
	name := qualifiedAttrName(n.Attr[i])
	old := n.Attr[i].Val
	n.Attr[i].Val = val
	b.onMutate(mutationRecord{typ: "attributes", target: n, attr: name, oldValue: old})
	b.afterAttr(n, name, old, val)
}

// removeAttrNS implements removeAttributeNS; a no-op when there is no such
// attribute.
func (b *bridge) removeAttrNS(n *html.Node, ns, local string) {
	i := attrIndexNS(n, ns, local)
	if i < 0 {
		return
	}
	if n.Attr[i].Namespace == "" {
		b.removeAttrMut(n, n.Attr[i].Key)
		return
	}
	name := qualifiedAttrName(n.Attr[i])
	old := n.Attr[i].Val
	n.Attr = append(n.Attr[:i], n.Attr[i+1:]...)
	b.onMutate(mutationRecord{typ: "attributes", target: n, attr: name, oldValue: old})
}

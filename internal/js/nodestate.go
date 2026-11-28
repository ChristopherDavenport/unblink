package js

import "golang.org/x/net/html"

// Per-node side state (a control's default and its uncommitted edit, a text
// selection, a scroll position, a dialog's return value) lives in maps keyed by
// node, and a map key keeps its node alive. A long-lived session's page that
// keeps replacing its controls would otherwise hold every one it ever had until
// the runtime closes. Entries are not dropped the moment a node leaves the
// tree — a script may move a node out and back, and it should come back with
// its state — but once a map outgrows its bound, the entries of nodes no longer
// in the document go, and the bound becomes twice what is left.

// nodeStateMin is the smallest bound: a page with fewer stateful nodes than this
// never has an entry dropped.
const nodeStateMin = 256

// trimNodeState drops m's entries for disconnected nodes when m has grown past
// *bound, then resets *bound. Call it after adding an entry.
func trimNodeState[V any](b *bridge, m map[*html.Node]V, bound *int) {
	if len(m) <= max(*bound, nodeStateMin) {
		return
	}
	for n := range m {
		if !b.isConnected(n) {
			delete(m, n)
		}
	}
	*bound = max(2*len(m), nodeStateMin)
}

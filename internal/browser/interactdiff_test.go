package browser_test

import (
	"context"
	"testing"

	"github.com/christopherdavenport/unblink/internal/browser"
)

const diffPage = `<html><body><main><h1>Shop</h1>
	<nav id="nav"><button id="menu" aria-expanded="false">Menu</button></nav>
	<form><label>Gift <input type="checkbox" id="gift" name="gift"></label>
	  <label>Note <input id="note" name="note"></label>
	  <label>PIN <input type="password" id="pin" name="pin"></label></form>
	<div id="modal" role="dialog"><button id="ok">OK</button><button id="cancel">Cancel</button></div>
	<button id="many">Load more</button><button id="noop">Nothing</button><ul id="list"></ul>
	<script>
	  var menu = document.getElementById('menu');
	  menu.addEventListener('click', function () {
	    menu.setAttribute('aria-expanded', 'true');
	    var ul = document.createElement('ul');
	    ul.innerHTML = '<li><a href="/account">Account</a></li><li><a href="/orders">Orders</a></li>' +
	      '<li><button id="logout">Log out</button></li>';
	    document.getElementById('nav').appendChild(ul);
	  });
	  document.getElementById('ok').addEventListener('click', function () {
	    document.getElementById('modal').remove();
	    var p = document.createElement('p'); p.textContent = 'Saved!'; document.querySelector('main').appendChild(p);
	  });
	  document.getElementById('many').addEventListener('click', function () {
	    var html = '';
	    for (var i = 0; i < 40; i++) html += '<li><a href="/item/' + i + '">Item ' + i + '</a></li>';
	    document.getElementById('list').innerHTML = html;
	  });
	</script></main></body></html>`

func interactDiff(t *testing.T, b *browser.Browser, req browser.InteractRequest) *browser.InteractResult {
	t.Helper()
	req.Session = "s"
	res, err := b.Interact(context.Background(), req)
	if err != nil {
		t.Fatalf("interact %+v: %v", req, err)
	}
	return res
}

func diffTexts(items []browser.DiffItem) map[string]browser.DiffItem {
	out := map[string]browser.DiffItem{}
	for _, it := range items {
		out[it.Text] = it
	}
	return out
}

// Opening a menu adds its links and controls and reports the toggle's
// aria-expanded change; nothing else is listed.
func TestInteractDiffMenuOpens(t *testing.T) {
	srv := serveHTML(t, diffPage)
	b := newJSBrowser(t)
	seedSession(t, b, "s", srv.URL)
	res := interactDiff(t, b, browser.InteractRequest{Selector: "#menu"})
	d := res.Diff
	if d == nil || d.Added == nil {
		t.Fatalf("diff = %+v", d)
	}
	links := diffTexts(d.Added.Links)
	if links["Account"].Href == "" || links["Orders"].Href == "" || len(d.Added.Links) != 2 {
		t.Errorf("added links = %+v", d.Added.Links)
	}
	if c, ok := diffTexts(d.Added.Controls)["Log out"]; !ok || c.Selector == "" || c.ID == "" {
		t.Errorf("added controls = %+v", d.Added.Controls)
	}
	if d.Removed != nil {
		t.Errorf("removed = %+v", d.Removed)
	}
	if len(d.Changed) != 1 || d.Changed[0].Text != "Menu" || d.Changed[0].Field != "expanded" ||
		d.Changed[0].Before != "false" || d.Changed[0].After != "true" {
		t.Errorf("changed = %+v", d.Changed)
	}
}

// Field state changes are reported against a key that survives typing (a
// field's id hashes its value); a password's value is never shown.
func TestInteractDiffFieldChanges(t *testing.T) {
	srv := serveHTML(t, diffPage)
	b := newJSBrowser(t)
	seedSession(t, b, "s", srv.URL)
	res := interactDiff(t, b, browser.InteractRequest{Actions: []browser.InteractAction{
		{Selector: "#gift"},
		{Selector: "#note", Event: "type", Value: "hello"},
		{Selector: "#pin", Event: "type", Value: "1234"},
	}})
	d := res.Diff
	if d == nil || d.Added != nil || d.Removed != nil {
		t.Fatalf("diff = %+v", d)
	}
	want := map[string][3]string{
		"Gift": {"checked", "false", "true"},
		"Note": {"value", "", "hello"},
		"PIN":  {"value", "", "(hidden)"},
	}
	if len(d.Changed) != len(want) {
		t.Errorf("changed = %+v", d.Changed)
	}
	for _, c := range d.Changed {
		w, ok := want[c.Text]
		if !ok || c.Field != w[0] || c.Before != w[1] || c.After != w[2] || c.Selector == "" {
			t.Errorf("change %+v, want %v", c, w)
		}
	}
}

// Removing a dialog removes its controls, and the text it added is counted
// and quoted.
func TestInteractDiffDialogRemoved(t *testing.T) {
	srv := serveHTML(t, diffPage)
	b := newJSBrowser(t)
	seedSession(t, b, "s", srv.URL)
	d := interactDiff(t, b, browser.InteractRequest{Selector: "#ok"}).Diff
	if d == nil || d.Removed == nil {
		t.Fatalf("diff = %+v", d)
	}
	gone := diffTexts(d.Removed.Controls)
	if _, ok := gone["OK"]; !ok {
		t.Errorf("removed controls = %+v", d.Removed.Controls)
	}
	if _, ok := gone["Cancel"]; !ok {
		t.Errorf("removed controls = %+v", d.Removed.Controls)
	}
	if d.Text == nil || d.Text.Added != 1 || len(d.Text.New) != 1 || d.Text.New[0] != "Saved!" || d.Text.Removed != 2 {
		t.Errorf("text = %+v", d.Text)
	}
}

// Each list is capped, the overflow counted; an action that changes nothing
// has no diff.
func TestInteractDiffCapsAndNoChange(t *testing.T) {
	srv := serveHTML(t, diffPage)
	b := newJSBrowser(t)
	seedSession(t, b, "s", srv.URL)
	d := interactDiff(t, b, browser.InteractRequest{Selector: "#many"}).Diff
	if d == nil || d.Added == nil || len(d.Added.Links) != 25 || d.Truncated != 15 {
		t.Fatalf("diff: %d links added, truncated %d", len(d.Added.Links), d.Truncated)
	}
	if d.Text == nil || d.Text.Added != 40 || len(d.Text.New) != 3 {
		t.Errorf("text = %+v", d.Text)
	}
	if res := interactDiff(t, b, browser.InteractRequest{Selector: "#noop"}); res.Diff != nil {
		t.Errorf("no-op click: diff = %+v", res.Diff)
	}
}

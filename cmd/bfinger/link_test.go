package main

import (
	"strings"
	"testing"

	"github.com/lightwebinc/bfinger/internal/reader/verify"
)

func linkNamed(lr *lookupResult, line string) *linkResult {
	for i := range lr.Links {
		if lr.Links[i].String() == line {
			return &lr.Links[i]
		}
	}
	return nil
}

// A link is the publisher's statement, and counts when the unit says the
// same: a link to another identity reads one-sided until that identity
// links back, and a link into an application this tool does not read stays
// unchecked. The store is replaced whole on each change and dropped with
// its last link.
func TestLinksAreTwoSidedOnlyWhenNamedBack(t *testing.T) {
	a := newE2EHome(t)
	b := a.peer()
	b.must("fund", "-blocks", "102")
	a.must("create", "alice@example.com", "-set", "status=one", "-yes")
	b.must("create", "bob@example.com", "-yes")
	keyA, keyB := a.identity(), b.identity()

	// Without -yes nothing is sent, and nothing is shown.
	a.must("link", "add", "knows", "bfinger:"+keyB)
	a.must("link", "list")
	if a.stdout != "" {
		t.Fatalf("a link built without -yes is listed:\n%s", a.stdout)
	}

	a.must("link", "add", "site", "bweb:example.com", "-yes")
	a.must("link", "add", "knows", "bfinger:"+strings.ToUpper(keyB), "-yes")
	a.must("link", "list")
	want := "knows bfinger:" + keyB + "\nsite bweb:example.com\n"
	if a.stdout != want {
		t.Fatalf("list:\n%s\nwant:\n%s", a.stdout, want)
	}
	if code := a.run("link", "add", "site", "bweb:example.com", "-yes"); code != 1 {
		t.Fatalf("adding a link twice: exit %d\n%s", code, a.stderr)
	}
	if code := a.run("link", "add", "Site", "bweb:example.com", "-yes"); code != 2 {
		t.Fatalf("a relation outside the grammar: exit %d\n%s", code, a.stderr)
	}

	_, lr := a.lookupJSON()
	if lr.Code != verify.Verified {
		t.Fatalf("record: %s %s", lr.Code, lr.Reason)
	}
	if st := storeNamed(lr, "links"); st == nil || !st.Code.OK() {
		t.Fatalf("links store: %+v", st)
	}
	if l := linkNamed(lr, "knows bfinger:"+keyB); l == nil || l.State != linkOneSided || l.Reason != "its record carries no links" {
		t.Fatalf("a link not named back: %+v", l)
	}
	if l := linkNamed(lr, "site bweb:example.com"); l == nil || l.State != linkUnchecked {
		t.Fatalf("a link into another application: %+v", l)
	}

	// The other side names it back.
	b.must("link", "add", "friend", "bfinger:"+keyA, "-yes")
	_, lr = a.lookupJSON()
	if l := linkNamed(lr, "knows bfinger:"+keyB); l == nil || l.State != linkTwoSided || l.Reason != "" {
		t.Fatalf("a link named back: %+v", l)
	}
	a.must("-yes", keyA, "-l")
	if !strings.Contains(a.stdout, "link       knows bfinger:"+keyB+" two-sided") ||
		!strings.Contains(a.stdout, "link       site bweb:example.com unchecked (this tool does not read bweb records)") {
		t.Fatalf("the long form:\n%s", a.stdout)
	}

	// The other side withdraws: one-sided again.
	b.must("link", "remove", "friend", "bfinger:"+keyA, "-yes")
	_, lr = a.lookupJSON()
	if l := linkNamed(lr, "knows bfinger:"+keyB); l == nil || l.State != linkOneSided {
		t.Fatalf("a link no longer named back: %+v", l)
	}
	_, lrB := b.lookupJSON()
	if storeNamed(lrB, "links") != nil || len(lrB.Links) != 0 {
		t.Fatalf("a record with no links left carries the store: %+v", lrB.Stores)
	}

	if code := a.run("link", "remove", "site", "bweb:example.org", "-yes"); code != 1 {
		t.Fatalf("removing a link not shown: exit %d", code)
	}
	a.must("link", "remove", "site", "bweb:example.com", "-yes")
	a.must("link", "list")
	if a.stdout != "knows bfinger:"+keyB+"\n" {
		t.Fatalf("list after a remove:\n%s", a.stdout)
	}
	// An identity that has ended no longer names anyone back, whatever its
	// last record carries.
	b.must("link", "add", "friend", "bfinger:"+keyA, "-yes")
	if _, lr = a.lookupJSON(); linkNamed(lr, "knows bfinger:"+keyB).State != linkTwoSided {
		t.Fatalf("named back again: %+v", lr.Links)
	}
	b.must("retire", "-confirm", "RETIRE", "-yes")
	_, lr = a.lookupJSON()
	if l := linkNamed(lr, "knows bfinger:"+keyB); l == nil || l.State != linkOneSided || l.Reason == "" {
		t.Fatalf("a link to a retired identity: %+v", l)
	}

	// The record's other content is untouched by a link change.
	_, lr = a.lookupJSON()
	if lr.Body["status"] != "one" {
		t.Fatalf("body after link changes: %v", lr.Body)
	}
}

// A links store that is not the one spelling of its links is refused whole:
// the reader reports the store and no link, and the owner's command says
// how to replace it.
func TestALinksStoreOutsideTheGrammarIsRefused(t *testing.T) {
	a := newE2EHome(t)
	a.must("create", "alice@example.com", "-store", "links=site bweb:b\nsite bweb:a", "-yes")
	_, lr := a.lookupJSON()
	st := storeNamed(lr, "links")
	if lr.Code != verify.Verified || st == nil || st.Code != verify.RefusedDecode || st.Body != nil || len(lr.Links) != 0 {
		t.Fatalf("record %s, store %+v, links %v", lr.Code, st, lr.Links)
	}
	if !strings.Contains(st.Reason, "ascending order") {
		t.Fatalf("reason %q", st.Reason)
	}
	if code := a.run("link", "list"); code != 1 || !strings.Contains(a.stderr, "status -unstore links") {
		t.Fatalf("list of a store this command did not write: exit %d\n%s", code, a.stderr)
	}
	if code := a.run("link", "add", "site", "bweb:c", "-store", "links=x", "-yes"); code != 2 {
		t.Fatalf("-store links beside link add: exit %d", code)
	}
}

package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/lightwebinc/bfinger/internal/reader/verify"
	"github.com/lightwebinc/bfinger/links"
)

// someKey is a key in the grammar's form that no identity published under.
func someKey(i int) string { return fmt.Sprintf("02%064x", i+1) }

// A lookup checks sixteen links and no more, whatever the record carries.
func TestALookupChecksSixteenLinksAndNoMore(t *testing.T) {
	a := newE2EHome(t)
	var set []links.Link
	for i := 0; i < maxLinkChecks+3; i++ {
		set = append(set, links.Link{Rel: "knows", Member: links.MemberBfinger, Unit: someKey(i)})
	}
	set = append(set, links.Link{Rel: "site", Member: "bweb", Unit: "example.com"})
	content, err := links.Format(set)
	if err != nil {
		t.Fatal(err)
	}
	a.must("create", "alice@example.com", "-store", "links="+content, "-yes")
	_, lr := a.lookupJSON()
	if lr.Code != verify.Verified || len(lr.Links) != len(set) {
		t.Fatalf("record %s, %d link(s)", lr.Code, len(lr.Links))
	}
	var asked, over, other int
	for _, l := range lr.Links {
		switch {
		case l.Member != links.MemberBfinger:
			other++
		case l.State == linkUnchecked && strings.HasPrefix(l.Reason, "more than"):
			over++
		default:
			asked++
		}
	}
	if asked != maxLinkChecks || over != 3 || other != 1 {
		t.Fatalf("asked %d, left unasked %d, other %d", asked, over, other)
	}
}

// An identity that has handed itself on names nobody back, as one that has
// ended does not.
func TestARotatedIdentityNamesNobodyBack(t *testing.T) {
	a := newE2EHome(t)
	b := a.peer()
	b.must("fund", "-blocks", "102")
	a.must("create", "alice@example.com", "-yes")
	b.must("create", "bob@example.com", "-yes")
	keyA, keyB := a.identity(), b.identity()
	a.must("link", "add", "knows", "bfinger:"+keyB, "-yes")
	b.must("link", "add", "friend", "bfinger:"+keyA, "-yes")
	if _, lr := a.lookupJSON(); linkNamed(lr, "knows bfinger:"+keyB).State != linkTwoSided {
		t.Fatalf("named back: %+v", lr.Links)
	}
	b.must("rotate", "-yes")
	_, lr := a.lookupJSON()
	if l := linkNamed(lr, "knows bfinger:"+keyB); l == nil || l.State != linkOneSided || !strings.Contains(l.Reason, "rotate") {
		t.Fatalf("a link to a rotated identity: %+v", l)
	}
}

// Without a check, which is how a -watch poll reads links, no link is asked
// about: a global with no host to ask would fail any check it made. A
// private store named links is that store's content and no link.
func TestLinksReadWithoutACheckAskNobody(t *testing.T) {
	content, err := links.Format([]links.Link{
		{Rel: "knows", Member: links.MemberBfinger, Unit: someKey(1)},
		{Rel: "site", Member: "bweb", Unit: "example.com"},
	})
	if err != nil {
		t.Fatal(err)
	}
	result := func(private bool) *lookupResult {
		return &lookupResult{Code: verify.Verified, Identity: someKey(9), Stores: []storeResult{{
			Name: links.Store, Code: verify.Verified, Private: private, Body: map[string]any{links.Store: content},
		}}}
	}
	lr := result(false)
	readLinks(context.Background(), &global{}, lr, false, os.Stderr)
	if len(lr.Links) != 2 {
		t.Fatalf("links %+v", lr.Links)
	}
	for _, l := range lr.Links {
		if l.State != linkUnchecked || l.Reason != "not asked" {
			t.Fatalf("a link read without a check: %+v", l)
		}
	}
	priv := result(true)
	readLinks(context.Background(), &global{}, priv, true, os.Stderr)
	if set, reason := storedLinks(priv); len(priv.Links) != 0 || set != nil || reason != "its links store is private" {
		t.Fatalf("a private store read as links: %+v, %q", priv.Links, reason)
	}
}

// The largest set the grammar allows is more than one sub-record: it is
// published in parts, read back whole, and changed like any other.
func TestTheLargestLinksStoreGoesRoundInParts(t *testing.T) {
	a := newE2EHome(t)
	var set []links.Link
	for i := 0; i < links.MaxLinks; i++ {
		set = append(set, links.Link{
			Rel: strings.Repeat("r", links.MaxToken), Member: strings.Repeat("m", links.MaxToken),
			Unit: fmt.Sprintf("%03d", i) + strings.Repeat("u", links.MaxUnit-3),
		})
	}
	content, err := links.Format(set)
	if err != nil || len(content) != links.MaxContent {
		t.Fatalf("the largest content is %d bytes, MaxContent %d: %v", len(content), links.MaxContent, err)
	}
	file := filepath.Join(t.TempDir(), "links")
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	a.must("create", "alice@example.com", "-store", "links=@"+file, "-yes")
	a.must("link", "list")
	if a.stdout != content+"\n" {
		t.Fatalf("list gives %d bytes, want %d", len(a.stdout), len(content)+1)
	}
	_, lr := a.lookupJSON()
	if st := storeNamed(lr, "links"); st == nil || !st.Code.OK() || st.Count < 2 || len(lr.Links) != links.MaxLinks {
		t.Fatalf("store %+v, %d link(s)", st, len(lr.Links))
	}
	if code := a.run("link", "add", "one", "bweb:more", "-yes"); code != 1 || !strings.Contains(a.stderr, "256") {
		t.Fatalf("a link past the most: exit %d\n%s", code, a.stderr)
	}
	a.must("link", "remove", set[0].Rel, set[0].Member+":"+set[0].Unit, "-yes")
	// A relation that begins with a hyphen goes after "--".
	a.must("link", "add", "-yes", "--", "-x", "bweb:example.com")
	a.must("link", "list")
	if n := strings.Count(a.stdout, "\n"); n != links.MaxLinks || !strings.HasPrefix(a.stdout, "-x bweb:example.com\n") {
		t.Fatalf("after a remove and an add: %d line(s)", n)
	}
}

// A check fetches a linked record's links store only as far as a store
// within the grammar reaches: a larger store of that name, which the record
// itself may carry and a direct lookup reads, costs a check nothing.
func TestALinkCheckDoesNotFetchAnOversizedStore(t *testing.T) {
	a := newE2EHome(t)
	b := a.peer()
	b.must("fund", "-blocks", "102")
	a.must("create", "alice@example.com", "-yes")
	file := filepath.Join(t.TempDir(), "big")
	if err := os.WriteFile(file, []byte(strings.Repeat("x", linkCheckBytes+70000)), 0o600); err != nil {
		t.Fatal(err)
	}
	b.must("create", "bob@example.com", "-store", "links=@"+file, "-yes")
	keyB := b.identity()
	a.must("link", "add", "knows", "bfinger:"+keyB, "-yes")

	// Read directly the store is fetched, and refused for what it says.
	_, lrB := b.lookupJSON()
	if st := storeNamed(lrB, "links"); st == nil || st.Code != verify.RefusedDecode {
		t.Fatalf("the store read directly: %+v", st)
	}
	// Through a check it is not fetched at all.
	_, lr := a.lookupJSON()
	l := linkNamed(lr, "knows bfinger:"+keyB)
	if l == nil || l.State != linkOneSided || l.Reason != "its links store is "+string(verify.Error) {
		t.Fatalf("a link to a record with an oversized links store: %+v", l)
	}
}

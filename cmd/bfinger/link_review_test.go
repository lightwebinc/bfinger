package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lightwebinc/bfinger/internal/protocol/record"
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
	if l == nil || l.State != linkOneSided || l.Reason != "its links store is larger than a links store can be" {
		t.Fatalf("a link to a record with an oversized links store: %+v", l)
	}
}

// twoWhoNameBack is alice with links to bob and carol, who both name her
// back: every check of her lookup would read two-sided if it ran whole.
func twoWhoNameBack(t *testing.T) (a *e2eHome, keyB, keyC string) {
	t.Helper()
	a = newE2EHome(t)
	b, c := a.peer(), a.peer()
	b.must("fund", "-blocks", "102")
	c.must("fund", "-blocks", "102")
	a.must("create", "alice@example.com", "-yes")
	b.must("create", "bob@example.com", "-yes")
	c.must("create", "carol@example.com", "-yes")
	keyA := a.identity()
	keyB, keyC = b.identity(), c.identity()
	b.must("link", "add", "knows", "bfinger:"+keyA, "-yes")
	c.must("link", "add", "knows", "bfinger:"+keyA, "-yes")
	a.must("link", "add", "knows", "bfinger:"+keyB, "-yes")
	a.must("link", "add", "knows", "bfinger:"+keyC, "-yes")
	return a, keyB, keyC
}

// A check that ran out of the bytes a lookup's checks share says nothing of
// the link: it reads unchecked, never one-sided. The bytes are those read
// off the network, the linked record's own answer among them, so a budget
// too small for one answer settles no link, and a check made with nothing
// left asks no host.
func TestACheckCutOffByTheBudgetReadsUnchecked(t *testing.T) {
	a, keyB, keyC := twoWhoNameBack(t)
	_, lr := a.lookupJSON()
	for _, k := range []string{keyB, keyC} {
		if l := linkNamed(lr, "knows bfinger:"+k); l == nil || l.State != linkTwoSided {
			t.Fatalf("with the whole budget: %+v", l)
		}
	}
	was := linkChecksBytes
	defer func() { linkChecksBytes = was }()

	// Too little for the first record's answer: both read unchecked,
	// and the second is not asked about at all.
	linkChecksBytes = 64
	a.host.Asked = nil
	_, lr = a.lookupJSON()
	if len(lr.Links) != 2 {
		t.Fatalf("%d link(s)", len(lr.Links))
	}
	for _, l := range lr.Links {
		if l.State != linkUnchecked || !strings.Contains(l.Reason, "budget") {
			t.Fatalf("a check on 64 bytes: %s %q", l.State, l.Reason)
		}
	}
	if n := a.host.Asked[lr.Links[1].Unit]; n != 0 {
		t.Fatalf("the host was asked %d time(s) about a link there was nothing left to check with", n)
	}

	// Enough for one check and not for two: the first is settled, the
	// second cut.
	for linkChecksBytes = 512; ; linkChecksBytes += linkChecksBytes / 8 {
		if linkChecksBytes > was {
			t.Fatal("no budget settles the first check alone")
		}
		_, lr = a.lookupJSON()
		if lr.Links[0].State == linkTwoSided {
			break
		}
		if l := lr.Links[0]; l.State != linkUnchecked || !strings.Contains(l.Reason, "budget") {
			t.Fatalf("a check cut by %d bytes: %s %q", linkChecksBytes, l.State, l.Reason)
		}
	}
	if l := lr.Links[1]; l.State != linkUnchecked || !strings.Contains(l.Reason, "budget") {
		t.Fatalf("the check the budget did not reach: %s %q", l.State, l.Reason)
	}
}

// A good links store larger than what the lookup has left to read is a cut
// check; one that declares more than a links store can hold is the store's
// own fault (TestALinkCheckDoesNotFetchAnOversizedStore).
func TestAStorePastWhatIsLeftReadsUnchecked(t *testing.T) {
	a := newE2EHome(t)
	b := a.peer()
	b.must("fund", "-blocks", "102")
	a.must("create", "alice@example.com", "-yes")
	keyA := a.identity()
	// A good links store, large enough to go round in parts.
	set := []links.Link{{Rel: "knows", Member: links.MemberBfinger, Unit: keyA}}
	for i := 1; i < links.MaxLinks; i++ {
		set = append(set, links.Link{
			Rel: strings.Repeat("r", links.MaxToken), Member: strings.Repeat("m", links.MaxToken),
			Unit: fmt.Sprintf("%03d", i) + strings.Repeat("u", links.MaxUnit-3),
		})
	}
	content, err := links.Format(set)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "links")
	if err := os.WriteFile(file, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	b.must("create", "bob@example.com", "-store", "links=@"+file, "-yes")
	keyB := b.identity()
	a.must("link", "add", "knows", "bfinger:"+keyB, "-yes")

	_, lr := a.lookupJSON()
	if l := linkNamed(lr, "knows bfinger:"+keyB); l == nil || l.State != linkTwoSided {
		t.Fatalf("with the whole budget: %+v", l)
	}
	was := linkChecksBytes
	linkChecksBytes = len(content) / 2
	defer func() { linkChecksBytes = was }()
	_, lr = a.lookupJSON()
	l := linkNamed(lr, "knows bfinger:"+keyB)
	if l == nil || l.State != linkUnchecked || !strings.Contains(l.Reason, "budget") {
		t.Fatalf("a store past what is left: %s %q", l.State, l.Reason)
	}
}

// What a host sends or withholds is no proof of anything: a linked record
// the host answers nothing for, or twice, or with another carrier, reads
// unchecked, and so does its links store. Only what the record signed
// makes a link one-sided.
func TestWhatAHostCanDoReadsUnchecked(t *testing.T) {
	a, keyB, keyC := twoWhoNameBack(t)
	other := func(h *fakeHost, identity string) map[string]any {
		return map[string]any{"beef": h.carriers[h.current[identity]], "outputIndex": 0}
	}
	cases := map[string]func(h *fakeHost, identity, carrier string, outs []map[string]any) []map[string]any{
		"no record": func(_ *fakeHost, _, carrier string, outs []map[string]any) []map[string]any {
			if carrier == "" {
				return nil
			}
			return outs
		},
		"the record twice over": func(_ *fakeHost, _, carrier string, outs []map[string]any) []map[string]any {
			if carrier == "" {
				return append(outs, outs...)
			}
			return outs
		},
		"no links carrier": func(_ *fakeHost, _, carrier string, outs []map[string]any) []map[string]any {
			if carrier != "" {
				return nil
			}
			return outs
		},
		"two links carriers": func(h *fakeHost, identity, carrier string, outs []map[string]any) []map[string]any {
			if carrier != "" {
				return append(outs, other(h, identity))
			}
			return outs
		},
		"another carrier": func(h *fakeHost, identity, carrier string, outs []map[string]any) []map[string]any {
			if carrier != "" {
				return []map[string]any{other(h, identity)}
			}
			return outs
		},
	}
	for name, tamper := range cases {
		a.host.Tamper = func(h *fakeHost, identity, carrier string, outs []map[string]any) []map[string]any {
			if identity != keyB {
				return outs
			}
			return tamper(h, identity, carrier, outs)
		}
		_, lr := a.lookupJSON()
		if l := linkNamed(lr, "knows bfinger:"+keyB); l == nil || l.State != linkUnchecked {
			t.Fatalf("%s: %+v", name, l)
		}
		if l := linkNamed(lr, "knows bfinger:"+keyC); l == nil || l.State != linkTwoSided {
			t.Fatalf("%s, the record the host left alone: %+v", name, l)
		}
	}
	a.host.Tamper = nil
}

// A host that wraps its answers in more than one answer may be is cut off
// at the bound, and what was read of it counts against the lookup: with
// less than that for the whole lookup, the next link is not asked about.
func TestAPaddedAnswerStopsAtTheBound(t *testing.T) {
	a, _, _ := twoWhoNameBack(t)
	_, lr := a.lookupJSON()
	// The checks run in the order the content lists the links.
	first, second := lr.Links[0].Unit, lr.Links[1].Unit
	a.host.Pad = map[string]int{first: 4 * linkCheckWire}
	defer func() { a.host.Pad = nil }()
	_, lr = a.lookupJSON()
	if l := lr.Links[0]; l.State != linkUnchecked || !strings.Contains(l.Reason, "exceeds the bound") {
		t.Fatalf("a check of a padded answer: %s %q", l.State, l.Reason)
	}
	if l := lr.Links[1]; l.State != linkTwoSided {
		t.Fatalf("the check after it, with the lookup's budget still there: %s %q", l.State, l.Reason)
	}

	was := linkChecksBytes
	linkChecksBytes = int(answerBytes(linkCheckBytes)) - 1
	defer func() { linkChecksBytes = was }()
	a.host.Asked = nil
	_, lr = a.lookupJSON()
	for _, l := range lr.Links {
		if l.State != linkUnchecked || !strings.Contains(l.Reason, "budget") {
			t.Fatalf("with less than one answer for the lookup: %s %q", l.State, l.Reason)
		}
	}
	if n := a.host.Asked[second]; n != 0 {
		t.Fatalf("the host was asked %d time(s) with the budget gone", n)
	}
}

// The budget is kept where the bytes arrive: a connection yields no byte
// past it, whatever the answer's length.
func TestTheWireBudgetReadsNoByteItDoesNotHave(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(bytes.Repeat([]byte("x"), 1<<20))
	}))
	defer srv.Close()
	w := newWireBudget(10000)
	w.begin(4000)
	resp, err := w.client().Get(srv.URL)
	if err == nil {
		_, err = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
	if err == nil || !strings.Contains(err.Error(), "budget") {
		t.Fatalf("a megabyte read on 4,000 bytes: %v", err)
	}
	if left, total := w.left(), w.total.Load(); left != 0 || total != 6000 {
		t.Fatalf("after the check's 4,000 bytes: check %d, lookup %d", left, total)
	}
	w.begin(linkCheckWire)
	if resp, err := w.client().Get(srv.URL); err == nil {
		_, _ = io.Copy(io.Discard, resp.Body)
		_ = resp.Body.Close()
	}
	if total := w.total.Load(); total != 0 || !w.spent() {
		t.Fatalf("after the lookup's 10,000 bytes: %d", total)
	}
}

// A sum of declared sizes past what a count holds is past any bound, not
// a small number.
func TestDeclaredSizesDoNotWrap(t *testing.T) {
	sr := storeResult{}
	man := &record.Manifest{Members: []record.Member{{Size: math.MaxUint64}, {Size: 2}}}
	readMembers(&sr, links.Store, man, &verify.StoreResult{Code: verify.Verified},
		func([32]byte) ([]verify.Item, []string, error) { t.Fatal("fetched"); return nil, nil, nil }, nil, 0)
	if sr.declared != math.MaxUint64 || sr.Code != verify.Error {
		t.Fatalf("declared %d, %s", sr.declared, sr.Code)
	}
}

// When the clock of a lookup's checks runs out, the links not yet settled
// read unchecked and say why.
func TestChecksCutOffByTheClockReadUnchecked(t *testing.T) {
	a, keyB, keyC := twoWhoNameBack(t)
	was := linkChecksTime
	linkChecksTime = time.Nanosecond
	defer func() { linkChecksTime = was }()
	_, lr := a.lookupJSON()
	if lr.Code != verify.Verified {
		t.Fatalf("the record itself: %s", lr.Code)
	}
	for _, k := range []string{keyB, keyC} {
		l := linkNamed(lr, "knows bfinger:"+k)
		if l == nil || l.State != linkUnchecked || !strings.Contains(l.Reason, "took more than") {
			t.Fatalf("a check past the clock: %+v", l)
		}
	}
}

// A links store kept private gives no links, and the lookup says so.
func TestAPrivateLinksStoreSaysWhyThereAreNoLinks(t *testing.T) {
	a := newE2EHome(t)
	a.must("create", "alice@example.com", "-private", "links=knows bfinger:"+someKey(0), "-yes")
	_, lr := a.lookupJSON("-open", storeKeyPath(a.home, "links"))
	if len(lr.Links) != 0 || !strings.Contains(lr.LinksNote, "private") {
		t.Fatalf("links %d, note %q", len(lr.Links), lr.LinksNote)
	}
	a.run("-l", "-yes", a.identity(), "-open", storeKeyPath(a.home, "links"))
	if !strings.Contains(a.stdout, "the store named links is private") {
		t.Fatalf("the long form gives no reason:\n%s\n%s", a.stdout, a.stderr)
	}
}

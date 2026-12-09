package links

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
)

const (
	keyA = "0279be667ef9dcbbac55a06295ce870b07029bfcdb2dce28d959f2815b16f81798"
	keyB = "02c6047f9441ed7d6d3045406e95c07cd85c778e4b8cef3ca7abac09b95c709ee5"
)

// The vector of docs/committed-record.md section 5, "The links store": the content, and the
// SHA-256 of its bytes, are frozen with the grammar.
const vector = "contact bbox:" + keyB + "\n" +
	"knows bfinger:" + keyA + "\n" +
	"site bweb:example.com"

func TestVector(t *testing.T) {
	got, err := Format([]Link{
		{"site", "bweb", "example.com"},
		{"knows", "bfinger", keyA},
		{"contact", "bbox", keyB},
		{"site", "bweb", "example.com"},
	})
	if err != nil || got != vector {
		t.Fatalf("Format = %q, %v", got, err)
	}
	sum := sha256.Sum256([]byte(got))
	if h := hex.EncodeToString(sum[:]); h != "68ac95f6f601f099ba4ff85135c494d79770ca3428711cf22f58cc61fc8973d5" {
		t.Fatalf("content sha256 %s", h)
	}
	if len(got) != 182 {
		t.Fatalf("content is %d bytes", len(got))
	}
	set, err := Parse(got)
	if err != nil || len(set) != 3 || set[2] != (Link{"site", "bweb", "example.com"}) {
		t.Fatalf("Parse = %v, %v", set, err)
	}
	if !Backs(set, keyA) || Backs(set, keyB) {
		t.Fatal("Backs: a bfinger link names its key back, a link of another member does not")
	}
}

func TestOneSpelling(t *testing.T) {
	a, b := "a x:1", "b x:1"
	bad := []string{
		"",
		a + "\n",
		b + "\n" + a,
		a + "\n" + a,
		a + "\n\n" + b,
		"a x",
		"ax:1",
		"A x:1",
		"a X:1",
		"a x:",
		"a x:one two",
		"a x:café",
		"a  x:1",
		" a x:1",
		"a x:1\r",
		"a x:1\x7f",
		"a x:1\x00",
		"a x:\x7f",
		"a\x00 x:1",
		strings.Repeat("a", MaxToken+1) + " x:1",
		"a " + strings.Repeat("x", MaxToken+1) + ":1",
		"a x:" + strings.Repeat("1", MaxUnit+1),
		"a bfinger:" + strings.ToUpper(keyA),
		"a bfinger:04" + keyA[2:],
		"a bfinger:00" + keyA[2:],
		"a bfinger:" + keyA[:64],
	}
	for _, c := range bad {
		if set, err := Parse(c); !errors.Is(err, ErrContent) {
			t.Errorf("Parse(%q) = %v, %v, want ErrContent", c, set, err)
		}
	}
	good := []string{
		a,
		a + "\n" + b,
		"a x:" + strings.Repeat("1", MaxUnit),
		"a x:b:c/d?e=f",
		strings.Repeat("a", MaxToken) + " " + strings.Repeat("x", MaxToken) + ":1",
	}
	for _, c := range good {
		set, err := Parse(c)
		if err != nil {
			t.Errorf("Parse(%q): %v", c, err)
			continue
		}
		if back, err := Format(set); err != nil || back != c {
			t.Errorf("Format(Parse(%q)) = %q, %v", c, back, err)
		}
	}
}

func TestBounds(t *testing.T) {
	var set []Link
	for i := 0; i < MaxLinks; i++ {
		set = append(set, Link{"r", "m", strings.Repeat("u", i+1)})
	}
	c, err := Format(set)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Parse(c); err != nil || len(got) != MaxLinks {
		t.Fatalf("%d links: %v", len(got), err)
	}
	if _, err := Format(append(set, Link{"s", "m", "u"})); !errors.Is(err, ErrContent) {
		t.Fatalf("one link too many: %v", err)
	}
	if _, err := Parse(c + "\ns m:u"); !errors.Is(err, ErrContent) {
		t.Fatalf("one line too many: %v", err)
	}
	if _, err := Format(nil); !errors.Is(err, ErrContent) {
		t.Fatalf("no links: %v", err)
	}
}

package private

import (
	"context"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"

	"github.com/lightwebinc/bcommon/groupseal"
	"github.com/lightwebinc/bfinger/internal/protocol/record"
)

// A group release opens with the epoch's receiving key and no other; a
// reader that predates it refuses it as a release; any changed member
// fails.
func TestGroupRelease(t *testing.T) {
	ctx := context.Background()
	pub, pubKey := protoWallet(t)
	other, _ := protoWallet(t)
	d, err := ec.NewPrivateKey()
	if err != nil {
		t.Fatal(err)
	}
	wrong, _ := ec.NewPrivateKey()
	gc := groupseal.Context{Hall: "lab_team_abcdefghij", Origin: [36]byte{1, 2}, Group: [16]byte{3}, Epoch: 2}
	k := Key{V: Version, IdentityKey: hex.EncodeToString(pubKey.Compressed()), Store: "plan", Count: 1,
		Head: strings.Repeat("ab", 32), CarrierKey: hex.EncodeToString(pubKey.Compressed()),
		Salt: strings.Repeat("5a", 32), ContentKey: strings.Repeat("01", 32)}
	cid := [32]byte{0xc1}

	rel, err := GroupRelease(ctx, pub, "t", nil, d.PubKey(), gc, &k, cid)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := GroupRelease(ctx, other, "t", nil, d.PubKey(), gc, &k, cid); err == nil {
		t.Fatal("a group release signed by another identity than the store's")
	}
	if strings.Contains(string(rel), k.ContentKey) {
		t.Fatal("the store key is in the clear")
	}
	if !IsGroupRelease(rel) {
		t.Fatal("not recognized")
	}
	info, err := ReadGroupRelease(rel)
	if err != nil || info.Context != gc || info.ContentID != cid || !info.Identity.IsEqual(pubKey) {
		t.Fatalf("%+v %v", info, err)
	}
	got, err := OpenGroupRelease(info, d)
	if err != nil || got.Store != "plan" || got.Content[0] != 0x01 {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := OpenGroupRelease(info, wrong); !errors.Is(err, ErrNotForYou) {
		t.Fatalf("another key: %v", err)
	}

	// A reader that predates the kind refuses it whole.
	if _, _, err := ReadRelease(rel); !errors.Is(err, ErrEnvelope) || !strings.Contains(err.Error(), "not a map of 7 members") {
		t.Fatalf("an older reader: %v", err)
	}
	if _, err := DecodeHandoff(rel); err == nil {
		t.Fatal("a group release read as a handoff")
	}
	// A person's release is not a group release.
	_, readerKey := protoWallet(t)
	prel, _ := Release(ctx, pub, "t", readerKey, &k, cid)
	if IsGroupRelease(prel) {
		t.Fatal("a person's release read as a group's")
	}
	if _, err := ReadGroupRelease(prel); !errors.Is(err, ErrEnvelope) {
		t.Fatalf("%v", err)
	}

	// Each member changed: the signature or the shape fails; the epoch
	// changed and re-signed by the identity does not open (the context is
	// bound).
	v, _ := record.DecodeValue(rel)
	m := v.(record.Map)
	for i := range m {
		if m[i].Key == "sig" {
			continue
		}
		c := append(record.Map(nil), m...)
		switch x := c[i].Val.(type) {
		case []byte:
			y := append([]byte(nil), x...)
			y[len(y)-1] ^= 1
			c[i].Val = y
		case string:
			c[i].Val = x + "x"
		case uint64:
			c[i].Val = x + 1
		}
		b, _ := record.Encode(c)
		if _, err := ReadGroupRelease(b); err == nil {
			t.Errorf("member %v changed and the release verified", m[i].Key)
		}
	}
	gc2 := gc
	gc2.Epoch = 3
	moved, _ := GroupRelease(ctx, pub, "t", nil, d.PubKey(), gc, &k, cid)
	mi, _ := ReadGroupRelease(moved)
	mi.Context = gc2
	if _, err := OpenGroupRelease(mi, d); !errors.Is(err, ErrNotForYou) {
		t.Fatalf("another epoch's context opened it: %v", err)
	}
}

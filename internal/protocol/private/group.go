package private

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"

	"github.com/lightwebinc/bcommon/groupseal"
	"github.com/lightwebinc/bfinger/internal/protocol/record"
)

// A group release is a release whose reader is a borg group, not a person:
// the store key sealed with bcommon groupseal to the receiving key of one
// epoch of one group, and signed by the identity as a person's release is.
// Every member of that epoch opens it, through its borg client; nobody
// else does. It names no member, so it is the same file for all of them
// and needs no delivery around it: whoever holds it may pass it on.
//
// It is a new envelope kind beside the release and the delivery, not a
// change to either: its own domain string, "bfinger group release v1",
// and its own member set (ten members, among them "hall", "origin",
// "group" and "epoch", and no "reader"). A reader that predates it reads a
// release as exactly seven members and a handoff as its own map, so it
// refuses a group release whole (ErrEnvelope, "not a map of 7 members", or
// the handoff's refusal) and never reads it as a release to someone.

// GroupReleaseDomain is the signature digest's domain string.
const GroupReleaseDomain = "bfinger group release v1"

// groupReleaseMembers is the number of members of a group release.
const groupReleaseMembers = 10

// GroupRelease seals key, the store key, to the group epoch gc names, whose
// receiving key is recv, and signs it with the identity's wallet w.
// contentID names the content it releases, the head's seal content id. rnd
// is the sealer's randomness (nil is crypto/rand).
func GroupRelease(ctx context.Context, w Wallet, originator string, rnd io.Reader, recv *ec.PublicKey, gc groupseal.Context, key *Key, contentID [32]byte) ([]byte, error) {
	id, err := identityOf(ctx, w, originator)
	if err != nil {
		return nil, err
	}
	if hex.EncodeToString(id.Compressed()) != key.IdentityKey {
		return nil, errors.New("private: the group release would be signed by another identity than the store's")
	}
	n, err := nonce()
	if err != nil {
		return nil, err
	}
	plain, err := key.Encode()
	if err != nil {
		return nil, err
	}
	sealed, err := groupseal.Seal(rnd, recv, gc, groupAAD(id.Compressed(), contentID, n), plain)
	if err != nil {
		return nil, fmt.Errorf("group release: %w", err)
	}
	m := groupMap(id.Compressed(), gc, contentID, n, sealed)
	d, err := digestOf(GroupReleaseDomain, m)
	if err != nil {
		return nil, err
	}
	sig, err := sign(ctx, w, originator, ReleaseSignature, d)
	if err != nil {
		return nil, fmt.Errorf("group release: %w", err)
	}
	return record.Encode(append(m, record.Pair{Key: "sig", Val: sig}))
}

// groupMap is a group release's members but its signature.
func groupMap(identity []byte, gc groupseal.Context, contentID, n [32]byte, sealed []byte) record.Map {
	return record.Map{
		{Key: "v", Val: uint64(EnvelopeVersion)},
		{Key: "identity", Val: identity},
		{Key: "hall", Val: gc.Hall},
		{Key: "origin", Val: gc.Origin[:]},
		{Key: "group", Val: gc.Group[:]},
		{Key: "epoch", Val: uint64(gc.Epoch)},
		{Key: "contentId", Val: contentID[:]},
		{Key: "nonce", Val: n[:]},
		{Key: "sealed", Val: sealed},
	}
}

// groupAAD binds the sealed key to the identity that signs the release,
// the content it names and its nonce: a wrap lifted into another release
// does not open.
func groupAAD(identity []byte, contentID, n [32]byte) []byte {
	h := sha256.New()
	h.Write([]byte(GroupReleaseDomain + "\x00"))
	h.Write(identity)
	h.Write(contentID[:])
	h.Write(n[:])
	return h.Sum(nil)
}

// GroupReleaseInfo is what a group release says in the clear.
type GroupReleaseInfo struct {
	Identity  *ec.PublicKey
	Context   groupseal.Context
	ContentID [32]byte
	nonce     [32]byte
	sealed    []byte
}

// IsGroupRelease reports whether b has a group release's shape: a map of
// ten members with a "hall". It checks nothing else; ReadGroupRelease does.
func IsGroupRelease(b []byte) bool {
	v, err := record.DecodeValue(b)
	if err != nil {
		return false
	}
	m, ok := v.(record.Map)
	if !ok || len(m) != groupReleaseMembers {
		return false
	}
	_, ok = m.Get("hall")
	return ok
}

// ReadGroupRelease checks a group release's shape and the identity's
// signature over it, without opening it.
func ReadGroupRelease(b []byte) (*GroupReleaseInfo, error) {
	m, err := decodeMap(b, groupReleaseMembers)
	if err != nil {
		return nil, err
	}
	info := &GroupReleaseInfo{}
	if info.Identity, err = getKey(m, "identity"); err != nil {
		return nil, err
	}
	hv, _ := m.Get("hall")
	hall, ok := hv.(string)
	if !ok || hall == "" || len(hall) > 255 {
		return nil, fmt.Errorf("%w: %q", ErrEnvelope, "hall")
	}
	info.Context.Hall = hall
	o, err := getBytes(m, "origin", groupseal.OriginLen)
	if err != nil {
		return nil, err
	}
	copy(info.Context.Origin[:], o)
	gr, err := getBytes(m, "group", groupseal.GroupLen)
	if err != nil {
		return nil, err
	}
	copy(info.Context.Group[:], gr)
	ev, _ := m.Get("epoch")
	e, ok := ev.(uint64)
	if !ok || e > 1<<32-1 {
		return nil, fmt.Errorf("%w: %q", ErrEnvelope, "epoch")
	}
	info.Context.Epoch = uint32(e)
	cid, err := getBytes(m, "contentId", 32)
	if err != nil {
		return nil, err
	}
	copy(info.ContentID[:], cid)
	n, err := getBytes(m, "nonce", 32)
	if err != nil {
		return nil, err
	}
	copy(info.nonce[:], n)
	if info.sealed, err = getBytes(m, "sealed", 0); err != nil {
		return nil, err
	}
	sig, err := getBytes(m, "sig", 0)
	if err != nil {
		return nil, err
	}
	// The members must be exactly these: a map of ten with another member
	// in place of one of them is not a group release.
	want := groupMap(info.Identity.Compressed(), info.Context, info.ContentID, info.nonce, info.sealed)
	unsigned := make(record.Map, 0, len(want))
	for _, p := range m {
		if p.Key != "sig" {
			unsigned = append(unsigned, p)
		}
	}
	a, err := record.Encode(unsigned)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrEnvelope, err)
	}
	bw, err := record.Encode(want)
	if err != nil || string(a) != string(bw) {
		return nil, fmt.Errorf("%w: not the group release's members", ErrEnvelope)
	}
	d, err := digestOf(GroupReleaseDomain, unsigned)
	if err != nil {
		return nil, err
	}
	if err := verifySig(ReleaseSignature, info.Identity, d, sig); err != nil {
		return nil, fmt.Errorf("group release: %w", err)
	}
	return info, nil
}

// ErrNotForYou is a group release this receiving key does not open.
var ErrNotForYou = errors.New("private: the group release does not open with this group key")

// OpenGroupRelease opens a group release with an epoch's receiving private
// key d, as a member's borg client derives it: the store key inside, which
// must be the identity's that signed it.
func OpenGroupRelease(info *GroupReleaseInfo, d *ec.PrivateKey) (*Parsed, error) {
	pt, err := groupseal.Open(d, info.Context, groupAAD(info.Identity.Compressed(), info.ContentID, info.nonce), info.sealed)
	if err != nil {
		return nil, ErrNotForYou
	}
	defer clear(pt)
	k, err := Parse(pt)
	if err != nil {
		return nil, err
	}
	if !k.Identity.IsEqual(info.Identity) {
		return nil, fmt.Errorf("%w: the store key is another identity's than the release's signer", ErrEnvelope)
	}
	return k, nil
}

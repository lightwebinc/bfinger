package main

// This is the one file that imports borg. To the rest of bfinger a borg
// group is one more kind of reader for a private store: grant seals the
// store key to the group's current receiving key (a group release), and a
// member opens it here, through borg's reader, which hands back the
// epoch's receiving key and nothing else.

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/bsv-blockchain/go-sdk/chainhash"
	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"
	"github.com/bsv-blockchain/go-sdk/wallet"

	"github.com/lightwebinc/bcommon/groupseal"
	"github.com/lightwebinc/bcommon/headers"
	"github.com/lightwebinc/bcommon/nodeapi"

	"github.com/lightwebinc/borg/borgrec"
	"github.com/lightwebinc/borg/hostclient"
	"github.com/lightwebinc/borg/nodespend"
	borgreader "github.com/lightwebinc/borg/reader"

	"github.com/lightwebinc/bfinger/internal/protocol/private"
	"github.com/lightwebinc/bfinger/internal/publisher/owner"
)

// borgPrefix opens a group on the command line: borg:HALL:ORIGIN:GROUP,
// the origin in 72 hex digits as borg prints it, the group by its id (32
// hex digits) or its name.
const borgPrefix = "borg:"

func isBorg(s string) bool { return strings.HasPrefix(strings.TrimSpace(s), borgPrefix) }

// groupRef is an organization, [hall, origin], and a group in it.
type groupRef struct {
	hall   string
	origin [borgrec.OriginLen]byte
	what   string
}

func (r groupRef) String() string {
	return borgPrefix + r.hall + ":" + hex.EncodeToString(r.origin[:]) + ":" + r.what
}

func parseGroupRef(s string) (groupRef, error) {
	var r groupRef
	parts := strings.SplitN(strings.TrimPrefix(strings.TrimSpace(s), borgPrefix), ":", 3)
	if len(parts) != 3 || parts[2] == "" || strings.Contains(parts[2], ":") {
		return r, fmt.Errorf("%q: want borg:HALL:ORIGIN:GROUP", s)
	}
	r.hall, r.what = parts[0], parts[2]
	if err := borgrec.CheckHall(r.hall); err != nil {
		return r, fmt.Errorf("%q: hall: %v", s, err)
	}
	b, err := hex.DecodeString(parts[1])
	if err != nil || len(b) != borgrec.OriginLen {
		return r, fmt.Errorf("%q: the origin is %d hex digits", s, 2*borgrec.OriginLen)
	}
	copy(r.origin[:], b)
	return r, nil
}

// borgBackends is what borg's reader asks of the outside: the hosts of a
// hall (trusted for nothing), a spend source and the reader's own headers.
type borgBackends struct {
	hosts   func(hall string) ([]borgreader.Host, error)
	spends  borgreader.Spends
	headers borgreader.Headers
}

// openBorgBackends makes them from the run's settings: the hosts given
// (-borg-hosts or borg_hosts), the chain view and the header source. Tests
// replace it.
var openBorgBackends = func(_ context.Context, g *global, bases []string) (*borgBackends, error) {
	if g.cfg.HeaderURL == "" {
		return nil, usage("a borg group is read against your own headers: set header_url")
	}
	view, err := g.chainView()
	if err != nil {
		return nil, err
	}
	if view == nil {
		return nil, usage("a borg group is read through a chain view that answers spends: set asset or chain")
	}
	// One host is taken when it is all that was given: a host is trusted
	// for nothing, and one that withholds can only leave a read
	// unverified.
	clients, err := hostclient.Clients(bases, hostclient.Options{Min: min(hostclient.MinHosts, len(bases))})
	if err != nil {
		return nil, usage("-borg-hosts: " + err.Error())
	}
	hc := g.headers()
	hc.Timeout = g.cfg.Timeout
	h := headerChain{c: hc}
	// "Unspent" names a block: the node's own best one when the chain
	// view is a node, else the header source's tip.
	var tip nodespend.Tip = h
	if a, ok := spendsOf(view).(*nodeapi.Asset); ok {
		tip = nodespend.AssetTip(a)
	}
	src := &nodespend.Source{Spends: view, Tip: tip, Proofs: view, Tx: view}
	return &borgBackends{
		hosts: func(hall string) ([]borgreader.Host, error) {
			hs := make([]borgreader.Host, len(clients))
			for i, c := range clients {
				hs[i] = c.ForHall(hall)
			}
			return hs, nil
		},
		spends:  nodespend.Spenders{src},
		headers: h,
	}, nil
}

// spendsOf is the source a chain view asks spends of.
func spendsOf(c nodeapi.Chain) nodeapi.SpendSource {
	if s, ok := c.(*nodeapi.Sources); ok {
		return s.Spends
	}
	return c
}

// headerChain is borg's Headers over the configured header source: the
// hash of a block by height is the source's checked header.
type headerChain struct{ c *headers.Client }

func (h headerChain) IsValidRootForHeight(ctx context.Context, root *chainhash.Hash, height uint32) (bool, error) {
	return h.c.IsValidRootForHeight(ctx, root, height)
}

func (h headerChain) CurrentHeight(ctx context.Context) (uint32, error) {
	return h.c.CurrentHeight(ctx)
}

func (h headerChain) HashAt(ctx context.Context, height uint32) (chainhash.Hash, error) {
	hd, err := h.c.HeaderAt(ctx, height)
	if err != nil {
		return chainhash.Hash{}, err
	}
	return hd.Hash, nil
}

// Tip is the best block, for nodespend.
func (h headerChain) Tip(ctx context.Context) (chainhash.Hash, uint32, error) {
	n, err := h.CurrentHeight(ctx)
	if err != nil {
		return chainhash.Hash{}, 0, err
	}
	hash, err := h.HashAt(ctx, n)
	return hash, n, err
}

// borgHosts is the hosts named by a flag, else by the config.
func (g *global) borgHosts(flagValue string) []string {
	v := flagValue
	if v == "" {
		v = g.cfg.BorgHosts
	}
	var out []string
	for _, s := range strings.Split(v, ",") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// groupsFile keeps, per group, the highest gseq and epoch this home has
// seen, so a later read never seals to an older epoch than one already
// seen (borg spec 11.6).
const groupsFile = "borg-groups.json"

// groupMemory is borg's reader memory whose groups part is that file.
type groupMemory struct {
	*borgreader.MemMemory
	path string
	mu   sync.Mutex
}

type seenGroup struct {
	Gseq  uint64 `json:"gseq"`
	Epoch uint64 `json:"epoch"`
}

func groupKey(hall string, origin [borgrec.OriginLen]byte, id [borgrec.GroupIDLen]byte) string {
	return hall + ":" + hex.EncodeToString(origin[:]) + ":" + hex.EncodeToString(id[:])
}

// load reads the file. One that cannot be read or parsed is an error,
// never an empty memory: an empty one would reset every group's floor
// and let a host roll a group back to an epoch already seen.
func (m *groupMemory) load() (map[string]seenGroup, error) {
	out := map[string]seenGroup{}
	if m.path == "" {
		return out, nil
	}
	raw, err := os.ReadFile(m.path)
	if errors.Is(err, os.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", m.path, err)
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("%s is corrupt (%w): it holds the epoch floor of every group this home has seen; restore it from a backup, or remove it knowing every floor goes with it", m.path, err)
	}
	return out, nil
}

func (m *groupMemory) Seen(hall string, origin [borgrec.OriginLen]byte, group [borgrec.GroupIDLen]byte) (uint64, uint64, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	all, err := m.load()
	if err != nil {
		// Checked when the client opened; a file broken since then fails
		// closed: no epoch is above this floor, so every read is refused.
		return math.MaxUint64, math.MaxUint64, true
	}
	s, ok := all[groupKey(hall, origin, group)]
	if g, e, ok2 := m.MemMemory.Seen(hall, origin, group); ok2 && (!ok || g > s.Gseq) {
		return g, max(e, s.Epoch), true
	}
	return s.Gseq, s.Epoch, ok
}

func (m *groupMemory) See(hall string, origin [borgrec.OriginLen]byte, group [borgrec.GroupIDLen]byte, gseq, epoch uint64) error {
	if err := m.MemMemory.See(hall, origin, group, gseq, epoch); err != nil {
		return err
	}
	if m.path == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	all, err := m.load()
	if err != nil {
		return err
	}
	k := groupKey(hall, origin, group)
	s := all[k]
	all[k] = seenGroup{Gseq: max(s.Gseq, gseq), Epoch: max(s.Epoch, epoch)}
	raw, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return err
	}
	return writePrivateFile(m.path, append(raw, '\n'))
}

// borgClient reads organizations for one run.
type borgClient struct {
	b   *borgBackends
	mem borgreader.Memory
	now func() time.Time
}

func (g *global) borgClient(ctx context.Context, hostsFlag string) (*borgClient, error) {
	bases := g.borgHosts(hostsFlag)
	if len(bases) == 0 {
		return nil, usage("a borg group needs its hall's hosts: -borg-hosts URL[,URL] (or borg_hosts)")
	}
	b, err := openBorgBackends(ctx, g, bases)
	if err != nil {
		return nil, err
	}
	mem := &groupMemory{MemMemory: borgreader.NewMemMemory()}
	if g.cfg.Home != "" {
		mem.path = filepath.Join(g.cfg.Home, groupsFile)
	}
	if _, err := mem.load(); err != nil {
		return nil, &exitError{1, err.Error()}
	}
	return &borgClient{b: b, mem: mem, now: time.Now}, nil
}

func (c *borgClient) org(ctx context.Context, hall string, origin [borgrec.OriginLen]byte) (*borgreader.Org, error) {
	hs, err := c.b.hosts(hall)
	if err != nil {
		return nil, err
	}
	r := &borgreader.Reader{Hosts: hs, Spends: c.b.spends, Headers: c.b.headers, Memory: c.mem, Now: c.now}
	return r.Read(ctx, hall, origin)
}

// groupID is the group named in org: its id in hex, or the one group whose
// records carry that name.
func groupID(ctx context.Context, org *borgreader.Org, what string) ([borgrec.GroupIDLen]byte, error) {
	var id [borgrec.GroupIDLen]byte
	if b, err := hex.DecodeString(what); err == nil && len(b) == borgrec.GroupIDLen {
		copy(id[:], b)
		_, err := org.Group(ctx, id)
		return id, err
	}
	ids, err := org.GroupIDs()
	if err != nil {
		return id, err
	}
	found := 0
	var errs []error
	for _, x := range ids {
		st, err := org.Group(ctx, x)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if st.Tip.Name == what {
			id = x
			found++
		}
	}
	switch {
	case len(errs) > 0:
		return id, fmt.Errorf("%d group(s) could not be read, so the name %q does not name one group for certain: name it by its id: %w", len(errs), what, errors.Join(errs...))
	case found == 1:
		return id, nil
	case found > 1:
		return id, fmt.Errorf("%d groups are named %q: name it by its id", found, what)
	}
	return id, fmt.Errorf("the organization has no group named %q", what)
}

// receiving is a sender's lookup of a group's current receiving key (borg
// spec 11.6): read from the organization's chain through this run's own
// headers, refused when its epoch is past the organization's own age limit
// or maxAge blocks (0: the organization's limit alone), or answers below
// the highest epoch this home has seen. A lookup that cannot be confirmed
// stops the grant: nothing is sealed to a key that was not read.
func (c *borgClient) receiving(ctx context.Context, ref groupRef, maxAge uint32) (*ec.PublicKey, groupseal.Context, error) {
	var gc groupseal.Context
	org, err := c.org(ctx, ref.hall, ref.origin)
	if err != nil {
		return nil, gc, err
	}
	id, err := groupID(ctx, org, ref.what)
	if err != nil {
		return nil, gc, err
	}
	rc, err := org.Receiving(ctx, id)
	if err != nil {
		return nil, gc, err
	}
	if rc.Epoch > borgrec.MaxEpoch {
		return nil, gc, fmt.Errorf("%s: epoch %d out of range", ref, rc.Epoch)
	}
	if maxAge > 0 {
		began, ok := org.Began(id, rc.Epoch)
		if !ok || org.TipHeight < began || org.TipHeight-began > maxAge {
			return nil, gc, fmt.Errorf("%s: epoch %d is past -group-max-age %d (began at %d, tip %d): the organization has not rotated the group's key", ref, rc.Epoch, maxAge, began, org.TipHeight)
		}
	}
	gc = groupseal.Context{Hall: ref.hall, Origin: ref.origin, Group: id, Epoch: uint32(rc.Epoch)} //nolint:gosec // checked above
	return rc.Key, gc, nil
}

// openGroupRelease is a member's borg client opening a group release: the
// epoch key of the epoch the release names, from this member's wrap, and
// from it the epoch's receiving key, which opens the store key. The epoch
// key never leaves this function.
func (c *borgClient) openGroupRelease(ctx context.Context, w wallet.Interface, originator string, info *private.GroupReleaseInfo) (*private.Parsed, error) {
	me, err := w.GetPublicKey(ctx, wallet.GetPublicKeyArgs{IdentityKey: true}, originator)
	if err != nil {
		return nil, fmt.Errorf("the wallet did not answer: %w", err)
	}
	gc := info.Context
	org, err := c.org(ctx, gc.Hall, gc.Origin)
	if err != nil {
		return nil, err
	}
	op, err := org.Open(ctx, w, me.PublicKey.Compressed(), gc.Group, uint64(gc.Epoch))
	switch {
	case errors.Is(err, borgreader.ErrNoWrap), errors.Is(err, borgreader.ErrNoEpoch):
		return nil, fmt.Errorf("%w: this identity holds no key of epoch %d of group %x (%v)", private.ErrNotForYou, gc.Epoch, gc.Group, err)
	case err != nil:
		return nil, err
	}
	defer func() {
		clear(op.Key[:])
		op.Receiving = nil
	}()
	return private.OpenGroupRelease(info, op.Receiving)
}

// groupReleaseExt is a group release file's extension.
const groupReleaseExt = ".bfg"

// grantGroup writes a group release of store to the group refArg names.
func grantGroup(ctx context.Context, g *global, sg private.Wallet, refArg string, store owner.Store, k *private.Key, cid [32]byte,
	hostsFlag string, maxAgeFlag uint, out string, stdout *os.File) error {
	if maxAgeFlag > borgrec.MaxEpoch {
		return usage(fmt.Sprintf("-group-max-age is at most %d blocks", uint64(borgrec.MaxEpoch)))
	}
	maxAge := uint32(maxAgeFlag) //nolint:gosec // bounded above
	ref, err := parseGroupRef(refArg)
	if err != nil {
		return usage(err.Error())
	}
	c, err := g.borgClient(ctx, hostsFlag)
	if err != nil {
		return err
	}
	recv, gc, err := c.receiving(ctx, ref, maxAge)
	if err != nil {
		return &exitError{1, fmt.Sprintf("%s: the group's current key could not be confirmed on its chain, and nothing was sealed: %v", ref, err)}
	}
	rel, err := private.GroupRelease(ctx, sg, g.cfg.Originator, nil, recv, gc, k, cid)
	if err != nil {
		return err
	}
	path := out
	if path == "" {
		path = filepath.Join(g.cfg.Home, releaseDir, fmt.Sprintf("%s-%x-e%d%s", store.Name, gc.Group[:4], gc.Epoch, groupReleaseExt))
	}
	if err := writePrivateFile(path, rel); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "group release of %q for %s, epoch %d, written to %s; every member of that epoch opens it with bfinger open\n",
		store.Name, ref, gc.Epoch, path)
	return nil
}

// openGroup opens a group release as a member: the signature, then the
// store key through borg.
func openGroup(ctx context.Context, g *global, sg wallet.Interface, raw []byte, hostsFlag string, stderr *os.File) (*private.Parsed, error) {
	info, err := private.ReadGroupRelease(raw)
	if err != nil {
		return nil, &exitError{1, err.Error()}
	}
	c, err := g.borgClient(ctx, hostsFlag)
	if err != nil {
		return nil, err
	}
	k, err := c.openGroupRelease(ctx, sg, g.cfg.Originator, info)
	if errors.Is(err, private.ErrNotForYou) || errors.Is(err, private.ErrEnvelope) {
		return nil, &exitError{1, err.Error()}
	}
	if err != nil {
		return nil, err
	}
	fmt.Fprintf(stderr, "group release for %s:%x:%x epoch %d; granted by %s\n", info.Context.Hall, info.Context.Origin, info.Context.Group,
		info.Context.Epoch, abbrev(hex.EncodeToString(info.Identity.Compressed())))
	return k, nil
}

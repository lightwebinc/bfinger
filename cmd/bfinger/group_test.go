package main

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	ec "github.com/bsv-blockchain/go-sdk/primitives/ec"

	"github.com/lightwebinc/borg/borgrec"
	"github.com/lightwebinc/borg/borgtest"
	"github.com/lightwebinc/borg/hostclient"
	borgreader "github.com/lightwebinc/borg/reader"

	"github.com/lightwebinc/bfinger/internal/protocol/private"
)

// partyOf is the borg test party whose key is a bfinger home's identity.
func partyOf(t *testing.T, name, home string) borgtest.Party {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(home, "identity.json"))
	if err != nil {
		t.Fatal(err)
	}
	var id struct {
		WIF string `json:"wif"`
	}
	if err := json.Unmarshal(raw, &id); err != nil {
		t.Fatal(err)
	}
	k, err := ec.PrivateKeyFromWif(id.WIF)
	if err != nil {
		t.Fatal(err)
	}
	return borgtest.NewParty(name, k)
}

// teamOrg is one organization in a borg test world with a group "Team"
// whose epoch key is wrapped to its members.
type teamOrg struct {
	w       *borgtest.World
	o       *borgtest.Org
	id      [borgrec.GroupIDLen]byte
	last    [32]byte
	gseq    uint64
	epoch   uint64
	members [][]byte
	hosts   []*borgtest.HTTPHost
	began   map[uint64]uint64
}

var teamDevice = borgtest.Devices[0]

func newTeamOrg(t *testing.T, members ...borgtest.Party) *teamOrg {
	t.Helper()
	w := borgtest.NewWorld()
	b := &teamOrg{w: w, o: borgtest.NewOrg(w, borgtest.Hall, borgtest.Root, "bfinger"), id: borgtest.GroupID("bfinger-team"), began: map[uint64]uint64{}}
	for _, m := range members {
		b.members = append(b.members, m.Pub())
	}
	g0 := b.o.GroupRecord(b.id, 0, 0, 0, [32]byte{}, nil, b.members, nil)
	e0, c0 := b.o.Group(borgtest.Root, g0)
	b.o.Mint(borgtest.Signers(borgtest.AllPerms, teamDevice), e0)
	b.last = c0
	b.release(t, 0, g0.Commitment, members...)
	return b
}

// release wraps epoch e's key to members, in a record of that epoch.
func (b *teamOrg) release(t *testing.T, e uint64, commitment [32]byte, members ...borgtest.Party) {
	t.Helper()
	wr, err := borgtest.WrapTo(b.o, borgtest.Root, b.id, e, commitment, b.o.EpochKey(b.id, e), members...)
	if err != nil {
		t.Fatal(err)
	}
	b.gseq++
	g := b.o.GroupRecord(b.id, b.gseq, e, b.began[e], b.last, b.members, nil, nil)
	g.Wraps = [][32]byte{b.o.Wrap(borgtest.Root, wr)}
	ent, c := b.o.Group(borgtest.Root, g)
	b.o.Step(teamDevice, []borgrec.Entry{ent}, nil)
	b.last = c
	for _, h := range b.hosts {
		h.Sync()
	}
}

// remove takes gone out: a new epoch, released to those who stay.
func (b *teamOrg) remove(t *testing.T, gone borgtest.Party, stay ...borgtest.Party) {
	t.Helper()
	b.gseq++
	b.epoch++
	b.began[b.epoch] = b.gseq
	g := b.o.GroupRecord(b.id, b.gseq, b.epoch, b.gseq, b.last, b.members, nil, [][]byte{gone.Pub()})
	ent, c := b.o.Group(borgtest.Root, g)
	b.o.Step(teamDevice, []borgrec.Entry{ent}, nil)
	b.last = c
	b.members = nil
	for _, m := range stay {
		b.members = append(b.members, m.Pub())
	}
	b.release(t, b.epoch, g.Commitment, stay...)
}

// serve starts two hosts over the world and points bfinger's borg at it.
func (b *teamOrg) serve(t *testing.T) string {
	t.Helper()
	b.hosts = []*borgtest.HTTPHost{borgtest.NewHTTPHost(b.w), borgtest.NewHTTPHost(b.w)}
	for _, h := range b.hosts {
		t.Cleanup(h.Close)
	}
	old := openBorgBackends
	openBorgBackends = func(_ context.Context, _ *global, bases []string) (*borgBackends, error) {
		return &borgBackends{
			hosts: func(hall string) ([]borgreader.Host, error) {
				return hostclient.Hosts(hall, bases, hostclient.Options{})
			},
			spends:  b.w.Spends(),
			headers: b.w.Headers(),
		}, nil
	}
	t.Cleanup(func() { openBorgBackends = old })
	return b.hosts[0].URL + "," + b.hosts[1].URL
}

func (b *teamOrg) ref(what string) string {
	return "borg:" + b.o.Hall + ":" + hex.EncodeToString(b.o.Origin[:]) + ":" + what
}

// R12: a private plan granted to a borg group opens for each member of
// the epoch it was sealed to and for nobody else; nothing names a member.
func TestGrantToABorgGroup(t *testing.T) {
	e := newE2EHome(t)
	e.must("create", "alice@example.com", "-set", "status=one", "-private", "plan=for the team", "-yes")
	bob, carol, eve := e.peer(), e.peer(), e.peer()
	pb, pc := partyOf(t, "bob", bob.home), partyOf(t, "carol", carol.home)
	team := newTeamOrg(t, pb, pc)
	hosts := team.serve(t)

	out := filepath.Join(t.TempDir(), "plan.bfg")
	e.must("grant", "plan", team.ref("Team"), "-borg-hosts", hosts, "-out", out)
	if !strings.Contains(e.stdout, "epoch 0") {
		t.Fatalf("grant:\n%s", e.stdout)
	}
	raw, _ := os.ReadFile(out)
	if strings.Contains(string(raw), "for the team") || !private.IsGroupRelease(raw) {
		t.Fatal("the group release carries the content, or is not one")
	}
	for _, p := range [][]byte{pb.Pub(), pc.Pub()} {
		if strings.Contains(string(raw), string(p)) {
			t.Fatal("the group release names a member")
		}
	}
	// A reader without -borg-hosts or borg_hosts is told what to set.
	if code := bob.run("open", out, "-yes"); code != 2 || !strings.Contains(bob.stderr, "-borg-hosts") {
		t.Fatalf("no hosts: exit %d\n%s", code, bob.stderr)
	}
	for _, m := range []*e2eHome{bob, carol} {
		m.must("open", out, "-borg-hosts", hosts, "-json", "-yes")
		var lr lookupResult
		if err := json.Unmarshal([]byte(m.stdout), &lr); err != nil {
			t.Fatalf("%v\n%s", err, m.stdout)
		}
		if st := storeNamed(&lr, "plan"); st == nil || !st.Code.OK() || st.Body["plan"] != "for the team" {
			t.Fatalf("member: %+v\n%s", st, m.stderr)
		}
		if !strings.Contains(m.stderr, "group release for") {
			t.Fatalf("no provenance line:\n%s", m.stderr)
		}
	}
	if code := eve.run("open", out, "-borg-hosts", hosts, "-yes"); code != 1 || !strings.Contains(eve.stderr, "holds no key") {
		t.Fatalf("an outsider: exit %d\n%s", code, eve.stderr)
	}
	// By its id as well as its name.
	byID := filepath.Join(t.TempDir(), "id.bfg")
	e.must("grant", "plan", team.ref(hex.EncodeToString(team.id[:])), "-borg-hosts", hosts, "-out", byID)
	bob.must("open", byID, "-borg-hosts", hosts, "-yes")
	// Carol leaves: a release made after it is sealed to the next epoch,
	// which she cannot open; the earlier release still opens for her.
	team.remove(t, pc, pb)
	next := filepath.Join(t.TempDir(), "next.bfg")
	e.must("grant", "plan", team.ref("Team"), "-borg-hosts", hosts, "-out", next)
	if !strings.Contains(e.stdout, "epoch 1") {
		t.Fatalf("after the removal:\n%s", e.stdout)
	}
	bob.must("open", next, "-borg-hosts", hosts, "-yes")
	if code := carol.run("open", next, "-borg-hosts", hosts, "-yes"); code != 1 {
		t.Fatalf("a removed member opened the next release: exit %d\n%s", code, carol.stderr)
	}
	carol.must("open", out, "-borg-hosts", hosts, "-yes")
	// A group that does not exist seals nothing.
	if code := e.run("grant", "plan", team.ref("Nobody"), "-borg-hosts", hosts, "-out", filepath.Join(t.TempDir(), "x")); code != 1 || !strings.Contains(e.stderr, "nothing was sealed") {
		t.Fatalf("no such group: exit %d\n%s", code, e.stderr)
	}
	// A malformed group name is a usage error.
	if code := e.run("grant", "plan", "borg:Bad:00:Team", "-borg-hosts", hosts); code != 2 {
		t.Fatalf("bad ref: exit %d\n%s", code, e.stderr)
	}
}

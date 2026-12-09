package main

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/bsv-blockchain/go-sdk/transaction"

	"github.com/lightwebinc/bfinger/internal/protocol/carrier"
	"github.com/lightwebinc/bfinger/internal/protocol/record"
	"github.com/lightwebinc/bfinger/internal/publisher/owner"
	"github.com/lightwebinc/bfinger/internal/reader/verify"
	"github.com/lightwebinc/bfinger/links"
)

func init() { ownerCommands["link"] = cmdLink }

// The three things a reader can say about a link. A link is the
// publisher's own statement; it counts when the unit says the same.
const (
	linkTwoSided  = "two-sided"
	linkOneSided  = "one-sided"
	linkUnchecked = "unchecked"
)

// maxLinkChecks bounds what one lookup spends on the links of a record: a
// record is an instruction to fetch, and each check is a lookup of its own.
const maxLinkChecks = 16

// What the checks of one lookup may cost beyond their count. A linked
// record is one a link chose, and a link is anybody's to write, so its
// `links` store is fetched only as far as a store within the grammar can
// reach: the content, and as much again for the carriers it travels in.
const linkCheckBytes = 2 * links.MaxContent

// linkCheckWire is what one check may read off the network: those carrier
// bytes as a host may spell them, four bytes of text for one, and 64 KiB
// for the connections and the wrapping of the answers they come in.
const linkCheckWire = 4*linkCheckBytes + 64<<10

// What the checks of one lookup share: bytes read off the network, counted
// as they arrive, and a clock. Variables so that a test can run them out.
var (
	linkChecksBytes = 4 * linkCheckWire
	linkChecksTime  = 30 * time.Second
)

// errCut is a check that did not finish for a reason of this reader's own
// or of the network's: it says nothing of the link.
var errCut = errors.New("the check was not finished")

const linksPrivate = "its links store is private"

// linkResult is one link as the reader saw it.
type linkResult struct {
	links.Link
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

// backer answers, for the units of one member, whether a unit's own record
// names an identity back. bfinger imports no other application, so the one
// backer built in is its own; a link of any other member reads unchecked
// here and is checked by a tool that knows that member's records.
type backer interface {
	Backs(ctx context.Context, unit, identityKeyHex string) (bool, string, error)
}

// fingerBacker checks a link to another bfinger identity: that identity's
// record, read and verified at the same host, carries a `links` store that
// names this identity.
type fingerBacker struct {
	g      *global
	base   string
	stderr *os.File
	// wire is what the checks of this lookup may still read.
	wire *wireBudget
}

// Backs answers no only on proof: the linked identity's record verified,
// and what it signed says the link is not returned. Whatever a host can
// bring about by what it sends or withholds is a check that did not
// finish, and reads unchecked.
func (b fingerBacker) Backs(ctx context.Context, unit, identityKeyHex string) (bool, string, error) {
	g := *b.g
	g.cfg.Host = b.base
	g.storesOnly = links.Store
	g.openKeys = nil
	g.storeLimit, g.wire = linkCheckBytes, b.wire
	b.wire.begin(linkCheckWire)
	lr, err := resolveAndVerify(ctx, &g, unit, b.stderr)
	if err != nil {
		return false, "", err
	}
	if !lr.Code.OK() {
		// No answer, two answers, a carrier withheld: a host's doing as
		// easily as the record's, and no verdict on the link.
		return false, "", fmt.Errorf("%w: its record is %s: %s", errCut, lr.Code, lr.Reason)
	}
	// A record that hands the identity on, or ends it, no longer speaks
	// for it: the links it carried forward were its past.
	if lr.Kind == kindName(record.KindRotate) || lr.Kind == kindName(record.KindRetire) {
		return false, "its identity has " + lr.Kind + "d", nil
	}
	for _, st := range lr.Stores {
		if st.Name != links.Store || st.Private || st.Code.OK() {
			continue
		}
		switch {
		case st.declared > links.MaxContent:
			// The manifest verified against the signed root: a store
			// that declares more than a links store can hold is not
			// one, however much of it this reader fetched.
			return false, "its links store is larger than a links store can be", nil
		case st.signed:
			return false, fmt.Sprintf("its links store is %s", st.Code), nil
		}
		// Not read whole, and not by anything the record signed.
		return false, "", fmt.Errorf("%w: its links store is %s: %s", errCut, st.Code, st.Reason)
	}
	set, reason := storedLinks(lr)
	if reason != "" {
		return false, reason, nil
	}
	if set == nil {
		return false, "its record carries no links", nil
	}
	if !links.Backs(set, identityKeyHex) {
		return false, "its links do not name this identity", nil
	}
	return true, "", nil
}

// storedLinks is the content of lr's `links` store: nil and no reason when
// the record carries none, a reason when it carries one that cannot be
// read as links. A store whose content is not the one spelling of its
// links is refused whole, and its body withdrawn, so that no reader acts
// on half of it.
func storedLinks(lr *lookupResult) ([]links.Link, string) {
	for i := range lr.Stores {
		st := &lr.Stores[i]
		if st.Name != links.Store {
			continue
		}
		// Links are shown, so the store is public: a private store of
		// that name, opened with a key the reader was handed, is that
		// store's own content and no link.
		if st.Private {
			return nil, linksPrivate
		}
		if !st.Code.OK() {
			return nil, fmt.Sprintf("its links store is %s", st.Code)
		}
		text, ok := st.Body[links.Store].(string)
		if !ok {
			return nil, "its links store carries no text"
		}
		set, err := links.Parse(text)
		if err != nil {
			st.Code, st.Reason, st.Body = verify.RefusedDecode, err.Error(), nil
			return nil, "its links store is " + string(verify.RefusedDecode)
		}
		return set, ""
	}
	return nil, ""
}

// readLinks fills lr.Links from a verified record's `links` store. With
// check, each link whose member has a backer is asked about, up to
// maxLinkChecks; without, every link reads unchecked.
func readLinks(ctx context.Context, g *global, lr *lookupResult, check bool, stderr *os.File) {
	if !lr.Code.OK() {
		return
	}
	set, reason := storedLinks(lr)
	if reason == linksPrivate {
		lr.LinksNote = "the store named links is private, and links are a public store"
	}
	wire := newWireBudget(linkChecksBytes)
	spentReason := fmt.Sprintf("the checks of this lookup read their budget of %d bytes", linkChecksBytes)
	backers := map[string]backer{links.MemberBfinger: fingerBacker{g: g, base: lr.base, stderr: stderr, wire: wire}}
	if check {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, linkChecksTime)
		defer cancel()
	}
	asked := 0
	for _, l := range set {
		res := linkResult{Link: l, State: linkUnchecked}
		b, known := backers[l.Member]
		switch {
		case !check:
			res.Reason = "not asked"
		case !known:
			res.Reason = "this tool does not read " + l.Member + " records"
		case l.Member == links.MemberBfinger && l.Unit == lr.Identity:
			res.State, res.Reason = linkOneSided, "a link to itself"
		case asked >= maxLinkChecks:
			res.Reason = fmt.Sprintf("more than %d links to check", maxLinkChecks)
		case ctx.Err() != nil:
			res.Reason = fmt.Sprintf("the checks of this lookup took more than %s", linkChecksTime)
		case wire.spent():
			// Nothing left to read with: no lookup is made.
			res.Reason = spentReason
		default:
			asked++
			ok, reason, err := b.Backs(ctx, l.Unit, lr.Identity)
			switch {
			case ok && err == nil:
				res.State = linkTwoSided
			case ctx.Err() != nil:
				// Whatever the check said, it said it of a lookup that
				// was cut off.
				res.Reason = fmt.Sprintf("the checks of this lookup took more than %s", linkChecksTime)
			case wire.spent():
				res.Reason = spentReason
			case wire.left() <= 0:
				res.Reason = fmt.Sprintf("the check read its budget of %d bytes", linkCheckWire)
			case err != nil:
				res.Reason = err.Error()
			default:
				res.State, res.Reason = linkOneSided, reason
			}
		}
		lr.Links = append(lr.Links, res)
	}
}

// publishedLinks is the set of links this home's current record carries,
// read from the carriers the state keeps.
func publishedLinks(st *owner.State) ([]links.Link, error) {
	if st == nil {
		return nil, nil
	}
	for _, s := range st.Stores {
		if s.Name != links.Store {
			continue
		}
		if s.Leaf != record.LeafPublic {
			return nil, &exitError{1, "this record's links store is private; `bfinger link` keeps a public one (drop it with `bfinger status -unstore links -yes` first)"}
		}
		var text strings.Builder
		for _, c := range s.Carriers {
			if c.Kind != record.KindSub {
				continue
			}
			tx, err := transaction.NewTransactionFromHex(c.RawHex)
			if err != nil {
				return nil, fmt.Errorf("links carrier %s: %w", c.Txid, err)
			}
			dec, err := carrier.Decode(tx)
			if err != nil {
				return nil, fmt.Errorf("links carrier %s: %w", c.Txid, err)
			}
			v, _ := dec.Record.Body.Get(links.Store)
			part, ok := v.(string)
			if !ok {
				return nil, fmt.Errorf("links carrier %s carries no links text", c.Txid)
			}
			text.WriteString(part)
		}
		set, err := links.Parse(text.String())
		if err != nil {
			return nil, &exitError{1, fmt.Sprintf("this record's links store was not written by `bfinger link` (%v); replace it with `bfinger status -unstore links -yes`, then add links again", err)}
		}
		return set, nil
	}
	return nil, nil
}

const linkUsage = `usage: bfinger link list
       bfinger link add <relation> <member>:<unit> [-yes]
       bfinger link remove <relation> <member>:<unit> [-yes]

A link shows a unit of another application under this identity: a relation
(a word of yours: site, contact, knows), the application (bweb, bbox,
bfinger), and the unit as that application names it. For bfinger the unit is
an identity key. A reader counts a link only when the unit names this
identity back.

add and remove publish an update, as status does, and take its flags. A
relation that begins with a hyphen goes after "--":
bfinger link add -yes -- -x bweb:example.com`

// cmdLink lists, adds or removes the links this identity shows. The links
// are one public store named links, replaced whole on each change; with
// none left the store is dropped.
func cmdLink(ctx context.Context, g *global, args []string, stdout, stderr *os.File) error {
	if helped(args, stdout, linkUsage) {
		return nil
	}
	if len(args) == 0 {
		return usage(linkUsage)
	}
	verb := args[0]
	if verb != "list" && verb != "add" && verb != "remove" {
		return usage(linkUsage)
	}
	var (
		tf   *transitionFlags
		rest []string
	)
	if verb != "list" {
		// The flags first: a usage error is answered before anything is
		// read.
		var err error
		if tf, rest, err = parseTransition("link "+verb, args[1:], stderr); err != nil {
			return err
		}
		if len(rest) != 2 {
			return usage(linkUsage)
		}
		if _, also := tf.store[links.Store]; also {
			return usage("link " + verb + ": -store links would replace the store this command writes")
		}
		if _, also := tf.private[links.Store]; also {
			return usage("link " + verb + ": the links store is public")
		}
	}
	st, err := owner.Load(g.cfg.Home)
	if err != nil {
		return err
	}
	if st == nil {
		return &exitError{1, "nothing published yet; use `bfinger create`"}
	}
	set, err := publishedLinks(st)
	if err != nil {
		return err
	}
	if verb == "list" {
		if len(args) != 1 {
			return usage(linkUsage)
		}
		for _, l := range set {
			fmt.Fprintln(stdout, l.String())
		}
		return nil
	}

	member, unit, ok := strings.Cut(rest[1], ":")
	if !ok {
		return usage(linkUsage)
	}
	l := links.Link{Rel: rest[0], Member: member, Unit: unit}
	if l.Member == links.MemberBfinger {
		// A key is one value however it is typed; the content has one
		// spelling of it.
		if kb, err := hex.DecodeString(l.Unit); err == nil && len(kb) == 33 {
			l.Unit = hex.EncodeToString(kb)
		}
	}
	if err := l.Check(); err != nil {
		return usage(err.Error())
	}
	at := -1
	for i := range set {
		if set[i] == l {
			at = i
		}
	}
	switch {
	case verb == "add" && at >= 0:
		return &exitError{1, "already shown: " + l.String()}
	case verb == "add":
		set = append(set, l)
	case at < 0:
		return &exitError{1, "not shown: " + l.String()}
	default:
		set = append(set[:at], set[at+1:]...)
	}
	if len(set) == 0 {
		tf.unstore = append(tf.unstore, links.Store)
	} else {
		content, err := links.Format(set)
		if err != nil {
			if errors.Is(err, links.ErrContent) {
				return &exitError{1, err.Error()}
			}
			return err
		}
		if tf.store == nil {
			tf.store = map[string]string{}
		}
		tf.store[links.Store] = content
	}

	s, err := newSession(ctx, g, tf, stdout, stderr)
	if err != nil {
		return err
	}
	if s.st.Kind == record.KindRetire {
		return &exitError{1, "this identity is retired"}
	}
	rec, w, prevTok, err := s.nextRecord(record.KindUpdate, tf)
	if err != nil {
		return err
	}
	if err := s.publish(ctx, rec, w, prevTok); err != nil {
		s.giveBack()
		return err
	}
	return nil
}

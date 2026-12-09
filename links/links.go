// Package links is the content of a bfinger `links` store: the units a
// principal chooses to show under its name, one line a link.
//
// The store is an ordinary public store (docs/committed-record.md section
// 5, "The links store"), so the content is text. The grammar is frozen by the first `links`
// store published:
//
//	content = link *( LF link )
//	link    = rel SP member ":" unit
//	rel     = 1*32( %x61-7A / DIGIT / "-" )   ; the relation
//	member  = 1*32( %x61-7A / DIGIT / "-" )   ; the application the unit is in
//	unit    = 1*256( %x21-7E )                ; the unit, as that application names it
//
// A content has 1 to 256 links, in ascending byte order of their lines, no
// line twice, and no line end after the last. One set of links therefore
// has exactly one content, and a reader refuses any other spelling of it.
//
// A link is the principal's own statement and nothing more. It counts only
// when it is two-sided: the unit's own record names this identity back.
// The package holds the grammar alone; what "names back" means is each
// application's, and Backs is the bfinger case.
//
// The package imports the standard library only, so any application can
// read a `links` store without importing the rest of bfinger.
package links

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// Store is the name of the store a record carries its links in.
const Store = "links"

// The bounds of the grammar.
const (
	MaxLinks = 256
	MaxToken = 32
	MaxUnit  = 256
)

// MaxContent is the most bytes a content can be: MaxLinks lines of the
// longest link, and a line end between each two.
const MaxContent = MaxLinks*(MaxToken+1+MaxToken+1+MaxUnit) + MaxLinks - 1

// MemberBfinger is the member of a link to another bfinger identity; its
// unit is that identity's key: a compressed public key, 66 lowercase hex
// characters beginning 02 or 03.
const MemberBfinger = "bfinger"

// ErrContent is every refusal of a content or of one link.
var ErrContent = errors.New("links")

// Link is one line: the relation, the application, and the unit in it.
type Link struct {
	Rel    string `json:"rel"`
	Member string `json:"member"`
	Unit   string `json:"unit"`
}

// String is the link's line.
func (l Link) String() string { return l.Rel + " " + l.Member + ":" + l.Unit }

func token(what, s string) error {
	if s == "" || len(s) > MaxToken {
		return fmt.Errorf("%w: %s is 1 to %d bytes", ErrContent, what, MaxToken)
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
			return fmt.Errorf("%w: %s is of a-z, 0-9 and -", ErrContent, what)
		}
	}
	return nil
}

// Check holds a link to the grammar.
func (l Link) Check() error {
	if err := token("a relation", l.Rel); err != nil {
		return err
	}
	if err := token("a member", l.Member); err != nil {
		return err
	}
	if l.Unit == "" || len(l.Unit) > MaxUnit {
		return fmt.Errorf("%w: a unit is 1 to %d bytes", ErrContent, MaxUnit)
	}
	for i := 0; i < len(l.Unit); i++ {
		if c := l.Unit[i]; c < 0x21 || c > 0x7e {
			return fmt.Errorf("%w: a unit is of printable ASCII, no space", ErrContent)
		}
	}
	if l.Member == MemberBfinger && !identityKey(l.Unit) {
		return fmt.Errorf("%w: a bfinger unit is an identity key, 66 lowercase hex characters beginning 02 or 03", ErrContent)
	}
	return nil
}

func identityKey(s string) bool {
	if len(s) != 66 || s[0] != '0' || (s[1] != '2' && s[1] != '3') {
		return false
	}
	for i := 0; i < len(s); i++ {
		if c := s[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// ParseLink reads one line.
func ParseLink(line string) (Link, error) {
	rel, rest, ok := strings.Cut(line, " ")
	if !ok {
		return Link{}, fmt.Errorf("%w: a link is `relation member:unit`", ErrContent)
	}
	member, unit, ok := strings.Cut(rest, ":")
	if !ok {
		return Link{}, fmt.Errorf("%w: a link is `relation member:unit`", ErrContent)
	}
	l := Link{Rel: rel, Member: member, Unit: unit}
	return l, l.Check()
}

// Parse reads a store's content. It refuses a content that is not the one
// spelling of its set of links: unsorted, a line twice, an empty line, a
// line end after the last, or more than MaxLinks.
func Parse(content string) ([]Link, error) {
	lines := strings.Split(content, "\n")
	if len(lines) > MaxLinks {
		return nil, fmt.Errorf("%w: more than %d links", ErrContent, MaxLinks)
	}
	out := make([]Link, 0, len(lines))
	for i, line := range lines {
		l, err := ParseLink(line)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", i+1, err)
		}
		if i > 0 && lines[i-1] >= line {
			return nil, fmt.Errorf("line %d: %w: lines are in ascending order, none twice", i+1, ErrContent)
		}
		out = append(out, l)
	}
	return out, nil
}

// Format is the content of a set of links: checked, sorted, each once. A
// set of none has no content, and a record carries no `links` store for it.
func Format(set []Link) (string, error) {
	if len(set) == 0 {
		return "", fmt.Errorf("%w: no links: a record with none carries no store", ErrContent)
	}
	lines := make([]string, 0, len(set))
	for _, l := range set {
		if err := l.Check(); err != nil {
			return "", err
		}
		lines = append(lines, l.String())
	}
	sort.Strings(lines)
	n := 1
	for i := 1; i < len(lines); i++ {
		if lines[i] != lines[n-1] {
			lines[n] = lines[i]
			n++
		}
	}
	lines = lines[:n]
	if len(lines) > MaxLinks {
		return "", fmt.Errorf("%w: more than %d links", ErrContent, MaxLinks)
	}
	return strings.Join(lines, "\n"), nil
}

// Backs reports whether set, the links of one bfinger identity, names the
// identity key back: a link whose member is bfinger and whose unit is that
// key, under any relation. It is what makes a link between two bfinger
// identities two-sided.
func Backs(set []Link, identityKeyHex string) bool {
	for _, l := range set {
		if l.Member == MemberBfinger && l.Unit == identityKeyHex {
			return true
		}
	}
	return false
}

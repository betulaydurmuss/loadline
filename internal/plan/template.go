package plan

import (
	"encoding/binary"
	"fmt"
	"math/rand/v2"
	"strconv"
	"strings"
	"time"
)

// Vars are what a template can draw on when it is rendered.
type Vars struct {
	// Seq counts the requests of a run from 1.
	Seq uint64
	// Rand is private to the caller; templates draw from it.
	Rand *rand.Rand
	Now  time.Time
}

// Template is a string with {{...}} placeholders:
//
//	{{seq}}         the request's number in the run
//	{{int 1 500}}   a whole number between the two, inclusive
//	{{pick a b c}}  one of the words
//	{{uuid}}        a random version 4 UUID
//	{{now}}         the time in Unix milliseconds
type Template struct {
	parts []part
}

type part struct {
	text string
	fn   string
	args []string
	lo   int64
	hi   int64
}

// Compile parses a template.
func Compile(s string) (*Template, error) {
	t := &Template{}
	for s != "" {
		i := strings.Index(s, "{{")
		if i < 0 {
			t.parts = append(t.parts, part{text: s})
			break
		}
		if i > 0 {
			t.parts = append(t.parts, part{text: s[:i]})
		}
		j := strings.Index(s[i:], "}}")
		if j < 0 {
			return nil, fmt.Errorf("unclosed {{ at %q", clip(s[i:]))
		}
		p, err := placeholder(strings.Fields(s[i+2 : i+j]))
		if err != nil {
			return nil, err
		}
		t.parts = append(t.parts, p)
		s = s[i+j+2:]
	}
	return t, nil
}

func placeholder(f []string) (part, error) {
	if len(f) == 0 {
		return part{}, fmt.Errorf("empty {{}}")
	}
	p := part{fn: f[0], args: f[1:]}
	switch p.fn {
	case "seq", "uuid", "now":
		if len(p.args) > 0 {
			return p, fmt.Errorf("{{%s}} takes no arguments", p.fn)
		}
	case "int":
		if len(p.args) != 2 {
			return p, fmt.Errorf("{{int}} wants two numbers, like {{int 1 100}}")
		}
		lo, err1 := strconv.ParseInt(p.args[0], 10, 64)
		hi, err2 := strconv.ParseInt(p.args[1], 10, 64)
		if err1 != nil || err2 != nil || hi < lo {
			return p, fmt.Errorf("{{int %s}}: want two whole numbers, the smaller first", strings.Join(p.args, " "))
		}
		p.lo, p.hi = lo, hi
	case "pick":
		if len(p.args) == 0 {
			return p, fmt.Errorf("{{pick}} wants at least one word")
		}
	default:
		return p, fmt.Errorf("unknown placeholder {{%s}}; want seq, int, pick, uuid or now", p.fn)
	}
	return p, nil
}

func clip(s string) string {
	if len(s) > 24 {
		return s[:24] + "..."
	}
	return s
}

// Static tells whether the template has no placeholders.
func (t *Template) Static() bool {
	for _, p := range t.parts {
		if p.fn != "" {
			return false
		}
	}
	return true
}

// Render fills in the placeholders.
func (t *Template) Render(v *Vars) string {
	if len(t.parts) == 1 && t.parts[0].fn == "" {
		return t.parts[0].text
	}
	var b strings.Builder
	for _, p := range t.parts {
		switch p.fn {
		case "":
			b.WriteString(p.text)
		case "seq":
			b.WriteString(strconv.FormatUint(v.Seq, 10))
		case "int":
			b.WriteString(strconv.FormatInt(p.lo+v.Rand.Int64N(p.hi-p.lo+1), 10))
		case "pick":
			b.WriteString(p.args[v.Rand.IntN(len(p.args))])
		case "uuid":
			b.WriteString(uuid(v.Rand))
		case "now":
			b.WriteString(strconv.FormatInt(v.Now.UnixMilli(), 10))
		}
	}
	return b.String()
}

func uuid(r *rand.Rand) string {
	var u [16]byte
	binary.LittleEndian.PutUint64(u[:8], r.Uint64())
	binary.LittleEndian.PutUint64(u[8:], r.Uint64())
	u[6] = u[6]&0x0f | 0x40
	u[8] = u[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", u[0:4], u[4:6], u[6:8], u[8:10], u[10:])
}

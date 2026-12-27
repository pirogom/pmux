package termlib

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"math/rand"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

type xtermStep struct {
	Write  []byte `json:"write,omitempty"`
	Resize []int  `json:"resize,omitempty"`
	Cursor []byte `json:"cursor,omitempty"` // sent by the daemon after a resize
}

type xtermCase struct {
	name   string
	Size   [2]int         `json:"size"`
	Steps  []xtermStep    `json:"steps"`
	Resync map[int][]byte `json:"resync"` // by number of steps done
	Widths [][2]int       `json:"widths,omitempty"`
}

// fill renders a resync after every n-th step.
func (c *xtermCase) fill(n int) {
	s := NewScreen(c.Size[0], c.Size[1])
	p := NewParser(s)
	c.Resync = map[int][]byte{0: p.Resync()}
	for i, st := range c.Steps {
		if st.Resize != nil {
			if s.Resize(st.Resize[0], st.Resize[1]) {
				c.Steps[i].Cursor = p.ResizeSequence()
			}
		} else {
			_, _ = p.Write(st.Write)
		}
		if (i+1)%n == 0 || i == len(c.Steps)-1 {
			c.Resync[i+1] = p.Resync()
		}
	}
}

func write(s string) xtermStep { return xtermStep{Write: []byte(s)} }

func resize(cols, rows int) xtermStep { return xtermStep{Resize: []int{cols, rows}} }

// TestResyncMatchesXterm restores xterm.js terminals from RenderResync at many
// points of a stream and checks that they equal, and keep equalling, a terminal
// that received the whole stream. It needs Node.js and frontend/node_modules.
func TestResyncMatchesXterm(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node not found")
	}
	frontend, _ := filepath.Abs("../../frontend")
	if _, err := os.Stat(filepath.Join(frontend, "node_modules/@xterm/headless")); err != nil {
		t.Skip("run npm install in frontend first")
	}

	var cases []*xtermCase
	for _, c := range xtermCases {
		c := c
		c.fill(1)
		cases = append(cases, &c)
	}
	// A resize that moves the cursor in the middle of a sequence.
	for i, cut := range [][2]string{
		{"\x1b", "[31mX"}, {"\x1b[3", "1mX"}, {"\x1b[2", "DX"}, {"\x1b]0;ti", "tle\x07X"}, {"\x1b]8;;http://", "x/\x1b\\X"},
		{"\x1bP1$", "qm\x1b\\X"}, {"\x1b_ab", "c\x1b\\X"}, {"\xed\x95", "\x9cX"}, {"\xf0\x9f", "\x91\x8dX"},
	} {
		c := &xtermCase{name: fmt.Sprintf("resize inside sequence %d", i), Size: [2]int{40, 6}, Steps: []xtermStep{
			write("top\r\n" + strings.Repeat("p", 35) + cut[0]), resize(16, 6), write(cut[1]), write("yz"),
		}}
		c.fill(1)
		if len(c.Steps[1].Cursor) == 0 {
			t.Errorf("%s: the cursor did not move", c.name)
		}
		cases = append(cases, c)
	}
	seeds := int64(600)
	if n, err := strconv.ParseInt(os.Getenv("PMUX_RANDOM_CASES"), 10, 64); err == nil {
		seeds = n
	}
	for seed := int64(0); seed < seeds; seed++ {
		cases = append(cases, randomCase(seed))
	}
	cases = append(cases, recordedCases(t)...)
	widths := &xtermCase{name: "widths"}
	for r, last := rune(0xA0), -1; r <= 0x10FFFF; r++ {
		if w := runeWidth(r); w != last {
			widths.Widths = append(widths.Widths, [2]int{int(r), w})
			last = w
		}
	}
	cases = append(cases, widths)

	// Starting Node and comparing cells is slow: split the cases.
	shards := min(6, runtime.GOMAXPROCS(0))
	for n := 0; n < shards; n++ {
		var part []*xtermCase
		for i := n; i < len(cases); i += shards {
			part = append(part, cases[i])
		}
		t.Run(fmt.Sprintf("shard%d", n), func(t *testing.T) {
			t.Parallel()
			compareWithXterm(t, node, frontend, part)
		})
	}
}

func compareWithXterm(t *testing.T, node, frontend string, cases []*xtermCase) {
	var in bytes.Buffer
	enc := json.NewEncoder(&in)
	for _, c := range cases {
		if err := enc.Encode(c); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command(node, "test/resync.mjs")
	cmd.Dir = frontend
	cmd.Stdin = &in
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("resync.mjs: %v\n%s", err, out)
	}
	results := bufio.NewScanner(bytes.NewReader(out))
	results.Buffer(nil, 1<<24)
	failed := 0
	for _, c := range cases {
		if !results.Scan() {
			t.Fatalf("no result for %s", c.name)
		}
		var res struct{ Diff string }
		if err := json.Unmarshal(results.Bytes(), &res); err != nil {
			t.Fatal(err)
		}
		if res.Diff == "" {
			continue
		}
		if failed++; failed > 3 {
			continue
		}
		t.Errorf("%s: %s", c.name, res.Diff)
		if strings.HasPrefix(c.name, "random") {
			t.Logf("%s", describe(c))
		}
	}
	if failed > 3 {
		t.Errorf("%d cases failed in total", failed)
	}
}

func describe(c *xtermCase) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "%dx%d:", c.Size[0], c.Size[1])
	for i, st := range c.Steps {
		if st.Resize != nil {
			fmt.Fprintf(&sb, " %d:resize%v", i+1, st.Resize)
		} else {
			fmt.Fprintf(&sb, " %d:%q", i+1, st.Write)
		}
	}
	return sb.String()
}

var xtermCases = []xtermCase{
	{name: "colored line end", Size: [2]int{10, 3}, Steps: []xtermStep{
		write("\x1b[44m   \x1b[0m\r\na\r\nb\r\nc\r\n"), write("\x1b[41mfull width\r\nx")}},
	{name: "pen survives", Size: [2]int{10, 3}, Steps: []xtermStep{
		write("\x1b[1;7;31mab"), write("cd\x1b[K"), write("\r\n\r\n\r\n")}},
	{name: "leave alternate screen", Size: [2]int{20, 4}, Steps: []xtermStep{
		write("$ one\r\n$ two\r\n$ three\r\n$ four\r\n$ tui"),
		write("\x1b[?1049h\x1b[2J\x1b[H\x1b[?25lTUI"), write("\x1b[3;5Hmore"),
		write("\x1b[?1049l\x1b[?25h"), write("\r\n$ ")}},
	{name: "scroll region", Size: [2]int{12, 6}, Steps: []xtermStep{
		write("1\r\n2\r\n3\r\n4\r\n5\r\n6"), write("\x1b[2;4r\x1b[4;1H"), write("\nA"), write("\x1b[?6h\x1b[2;2HB"), write("\n\n\nC")}},
	{name: "saved cursor", Size: [2]int{12, 4}, Steps: []xtermStep{
		write("ab\x1b[32m\x1b7\x1b[0m\r\nc\r\nd\r\ne\r\nf"), write("\x1b8X"), write("\x1b[?1049h\x1b[2;2H\x1b7"), write("\x1b[H\x1b8Y")}},
	{name: "pending wrap", Size: [2]int{5, 3}, Steps: []xtermStep{
		write("abcde"), write("f"), write("\x1b[Habcd한"), write("글"), write("\x1b[H12345\x1b[K"), write("6")}},
	{name: "keyboard protocols", Size: [2]int{20, 3}, Steps: []xtermStep{
		write("prompt\x1b[>4;2m\x1b[>1u\x1b[?u"), write("text\x1b[<u\x1b[?1$p\x1b[?2026$p"), write("x\x1b[>0q\x1b[4:3mcurly\x1b[4:0m\x1b[38:2::1:2:3mrgb")}},
	{name: "strings", Size: [2]int{20, 3}, Steps: []xtermStep{
		write("a\x1b_Gi=1;AAAA\x1b\\b\x1bPq#0\x07x\x1b\\c\x1b^pm\x1b\\d\x1b%Ge\x1b]0;t\x1b[31mf"), write("\x1b]2;title\x07g")}},
	{name: "wide", Size: [2]int{9, 3}, Steps: []xtermStep{
		write("한글한글한글"), write("\x1b[1;2Hx"), write("\x1b[1;5H\x1b[K"), write("\x1b[2;1H✅ ⚡e\u0301"), write("\x1b[2;2H\x1b[P\x1b[2@")}},
	{name: "erase display keeps cursor", Size: [2]int{10, 3}, Steps: []xtermStep{
		write("a\r\nb\r\nc\r\nd"), write("\x1b[2Jx"), write("\x1b[3Jy")}},
	{name: "soft reset", Size: [2]int{10, 3}, Steps: []xtermStep{
		write("\x1b[31;2;3m\x1b[2;3r\x1b[?2004h\x1b[?1000hab"), write("\x1b[!pcd")}},
	{name: "hyperlinks", Size: [2]int{8, 3}, Steps: []xtermStep{
		write("a\x1b]8;id=1;https://example.com/?a;b\x1b\\link"), write(" wraps\x1b[0m"), write("on\x1b]8;;\x07 end"), write("\r\n\n")}},
	{name: "attach inside a sequence", Size: [2]int{20, 3}, Steps: []xtermStep{
		write("a\x1b"), write("[3"), write("1mred\x1b]0;ti"), write("tle\x07b\xed"), write("\x95\x9cc\x1bP"), write("q#0\x1b"), write("\\d")}},
	{name: "line drawing", Size: [2]int{10, 3}, Steps: []xtermStep{
		write("\x1b(0lqk"), write("x\x1b(Bx"), write("\x1b)0\x0eq"), write("q\x0fq")}},
	{name: "resize", Size: [2]int{20, 5}, Steps: []xtermStep{
		write("a long line that wraps around the edge\r\n짧은 줄 한글 한글 한글 한글\r\nend\r\n$ "),
		resize(13, 5), resize(13, 3), write("ls\r\nout"), resize(30, 8), write("\r\n$ "), resize(9, 2), resize(40, 10)}},
}

// unfinished finds a sequence to cut, except REP: it needs the character before.
var unfinished = regexp.MustCompile("\x1b(\\[[^@-~]*[@-ac-~]|[78DEM])")

// randomCase builds a stream from the sequences terminal programs use.
func randomCase(seed int64) *xtermCase {
	r := rand.New(rand.NewSource(seed))
	c := &xtermCase{name: fmt.Sprintf("random %d", seed), Size: [2]int{4 + r.Intn(20), 2 + r.Intn(8)}}
	texts := []string{"a", "hello", " ", "한", "글자", "✅", "e\u0301", "long text that will wrap", "\r\n", "\r\n", "\n", "\r", "\b", "\t"}
	seqs := []string{"\x1b[%dA", "\x1b[%dB", "\x1b[%dC", "\x1b[%dD", "\x1b[%dE", "\x1b[%dF", "\x1b[%dG", "\x1b[%dd",
		"\x1b[%d;%dH", "\x1b[%dL", "\x1b[%dM", "\x1b[%dP", "\x1b[%d@", "\x1b[%dX", "\x1b[%dS", "\x1b[%dT", "\x1b[%d;%dr", "\x1b[%db", "\x1b[%dI", "\x1b[%dZ"}
	fixed := []string{"\x1b[K", "\x1b[1K", "\x1b[2K", "\x1b[J", "\x1b[1J", "\x1b[2J", "\x1b[3J", "\x1b7", "\x1b8", "\x1bM", "\x1bD", "\x1bE",
		"\x1b[?1049h", "\x1b[?1049l", "\x1b[?1049l", "\x1b[?25l", "\x1b[?25h", "\x1b[?7l", "\x1b[?7h", "\x1b[?7h", "\x1b[?6h", "\x1b[?6l", "\x1b[?6l", "\x1b[4h", "\x1b[4l", "\x1b[4l",
		"\x1b[r", "\x1b[m", "\x1b[m", "\x1b[7m", "\x1b[31m", "\x1b[44m", "\x1b[48;5;236m", "\x1b[38;2;1;2;3;1m", "\x1b[4:3m", "\x1b[>4;2m", "\x1b[<u", "\x1b[!p", "\x1b[?2004h", "\x1b[?1002;1006h"}
	for i := 0; i < 30; i++ {
		// NUL ends the previous character: combining marks and REP cannot
		// refer to one printed before the resync.
		var sb strings.Builder
		sb.WriteByte(0)
		for j := 0; j < 4; j++ {
			switch k := r.Intn(10); {
			case k < 5:
				sb.WriteString(texts[r.Intn(len(texts))])
			case k < 7:
				f := seqs[r.Intn(len(seqs))]
				args := []any{r.Intn(12), r.Intn(12)}[:strings.Count(f, "%d")]
				sb.WriteString(fmt.Sprintf(f, args...))
			default:
				sb.WriteString(fixed[r.Intn(len(fixed))])
			}
		}
		text := sb.String()
		// Now and then a client attaches in the middle of a sequence.
		if at := unfinished.FindStringIndex(text); at != nil && seed%3 == 0 {
			cut := at[1] - 1 - r.Intn(at[1]-at[0]-1)
			c.Steps = append(c.Steps, write(text[:cut]))
			text = text[cut:]
		}
		c.Steps = append(c.Steps, write(text))
		if seed%2 == 1 && r.Intn(8) == 0 {
			c.Steps = append(c.Steps, resize(4+r.Intn(20), 2+r.Intn(8)))
		}
	}
	c.fill(1)
	return c
}

// recordedCases loads recordings of real programs from PMUX_RECORDINGS: JSON
// lines holding "size", "out" (base64), "resize" or "redraw".
func recordedCases(t *testing.T) []*xtermCase {
	dir := os.Getenv("PMUX_RECORDINGS")
	if dir == "" {
		return nil
	}
	files, _ := filepath.Glob(filepath.Join(dir, "*.jsonl"))
	if len(files) == 0 {
		t.Fatalf("no recordings in %s", dir)
	}
	var cases []*xtermCase
	for _, file := range files {
		data, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		c := &xtermCase{name: filepath.Base(file)}
		for _, line := range bytes.Split(bytes.TrimSpace(data), []byte("\n")) {
			var e struct {
				Size, Resize []int
				Out          []byte
			}
			if err := json.Unmarshal(line, &e); err != nil {
				t.Fatal(err)
			}
			switch {
			case e.Size != nil:
				c.Size = [2]int{e.Size[0], e.Size[1]}
			case e.Resize != nil:
				c.Steps = append(c.Steps, resize(e.Resize[0], e.Resize[1]))
			case e.Out != nil:
				c.Steps = append(c.Steps, xtermStep{Write: e.Out})
			}
		}
		c.fill(1 + len(c.Steps)/60)
		cases = append(cases, c)
	}
	return cases
}

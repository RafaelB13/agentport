package companion

import (
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// The logs view's logic (web/src/lib/logs.js, plain JavaScript) runs in Node:
// a follow drops the lines of the cursor's second it repeats, once each, the
// buffer keeps the newest lines, timestamps split off, file names are safe.
func TestPanelLogsLogicRunsInNode(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is not installed")
	}
	module, err := filepath.Abs(filepath.Join("..", "..", "web", "src", "lib", "logs.js"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(module); err != nil {
		t.Fatal(err)
	}
	moduleURL := (&url.URL{Scheme: "file", Path: "/" + strings.TrimPrefix(filepath.ToSlash(module), "/")}).String()
	program := "import { followStart, dropRepeated, appendCapped, splitStamp, logFileName, MAX_LINES } from " + strconv.Quote(moduleURL) + ";\n" + `
const bad = [];
const eq = (name, got, want) => { if (JSON.stringify(got) !== JSON.stringify(want)) bad.push(name + ': got ' + JSON.stringify(got) + ' want ' + JSON.stringify(want)); };

const shown = ['a 1', 'b 50.1', 'c 50.5', 'c 50.5'];
eq('followStart', followStart(shown, 3), { pending: ['b 50.1', 'c 50.5', 'c 50.5'] });
eq('followStart clamps', followStart(shown, 99).pending.length, 4);
eq('followStart none', followStart(shown, 0), { pending: [] });
eq('followStart undefined', followStart([], undefined), { pending: [] });

// The follow repeats the boundary lines (here out of order) before new ones.
let state = dropRepeated(['b 50.1', 'c 50.5', 'c 50.5'], ['c 50.5', 'b 50.1', 'd 50.9']);
eq('drop first batch', state, { lines: ['d 50.9'], pending: ['c 50.5'] });
state = dropRepeated(state.pending, ['c 50.5', 'c 50.5', 'e 51']);
eq('drop once each', state, { lines: ['c 50.5', 'e 51'], pending: [] });
eq('nothing pending', dropRepeated([], ['x']), { lines: ['x'], pending: [] });

eq('append', appendCapped(['a'], ['b', 'c'], 5), ['a', 'b', 'c']);
eq('append caps', appendCapped(['a', 'b', 'c'], ['d', 'e'], 3), ['c', 'd', 'e']);
eq('append nothing', appendCapped(['a'], [], 3), ['a']);
eq('max lines', MAX_LINES >= 1000, true);

eq('docker stamp', splitStamp('2026-11-27T19:47:50.123456789Z GET / 200'), ['2026-11-27T19:47:50.123456789Z', 'GET / 200']);
eq('journal stamp', splitStamp('2026-11-27T19:47:50+0000 box nginx[101]: up'), ['2026-11-27T19:47:50+0000', 'box nginx[101]: up']);
eq('no stamp', splitStamp('plain line'), ['', 'plain line']);

const at = new Date(2026, 10, 27, 9, 5, 3);
eq('file name', logFileName('db (shop)', 5432, at), 'agentport-db-shop-5432-20261127-090503.txt');
eq('file name unsafe', logFileName('../../etc/passwd', 80, at), 'agentport-etc-passwd-80-20261127-090503.txt');
eq('file name empty', logFileName('', 80, at), 'agentport-service-80-20261127-090503.txt');
if (bad.length) { console.error(bad.join('\n')); process.exit(1); }
`
	file := filepath.Join(t.TempDir(), "logs.mjs")
	if err := os.WriteFile(file, []byte(program), 0600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command(node, file).CombinedOutput(); err != nil {
		t.Fatalf("logs logic: %v\n%s", err, out)
	}
}

package controller

import (
	"fmt"
	"math"
	"math/rand"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/go-rod/rod"
	"github.com/go-rod/rod/lib/proto"
)

// --- Key code mapping for CDP keyboard events ---

type keyInfo struct {
	Key                   string
	Code                  string
	WindowsVirtualKeyCode int
	Shift                 bool
}

var keyMap = map[rune]keyInfo{
	'a': {"a", "KeyA", 65, false}, 'b': {"b", "KeyB", 66, false}, 'c': {"c", "KeyC", 67, false},
	'd': {"d", "KeyD", 68, false}, 'e': {"e", "KeyE", 69, false}, 'f': {"f", "KeyF", 70, false},
	'g': {"g", "KeyG", 71, false}, 'h': {"h", "KeyH", 72, false}, 'i': {"i", "KeyI", 73, false},
	'j': {"j", "KeyJ", 74, false}, 'k': {"k", "KeyK", 75, false}, 'l': {"l", "KeyL", 76, false},
	'm': {"m", "KeyM", 77, false}, 'n': {"n", "KeyN", 78, false}, 'o': {"o", "KeyO", 79, false},
	'p': {"p", "KeyP", 80, false}, 'q': {"q", "KeyQ", 81, false}, 'r': {"r", "KeyR", 82, false},
	's': {"s", "KeyS", 83, false}, 't': {"t", "KeyT", 84, false}, 'u': {"u", "KeyU", 85, false},
	'v': {"v", "KeyV", 86, false}, 'w': {"w", "KeyW", 87, false}, 'x': {"x", "KeyX", 88, false},
	'y': {"y", "KeyY", 89, false}, 'z': {"z", "KeyZ", 90, false},
	'A': {"A", "KeyA", 65, true}, 'B': {"B", "KeyB", 66, true}, 'C': {"C", "KeyC", 67, true},
	'D': {"D", "KeyD", 68, true}, 'E': {"E", "KeyE", 69, true}, 'F': {"F", "KeyF", 70, true},
	'G': {"G", "KeyG", 71, true}, 'H': {"H", "KeyH", 72, true}, 'I': {"I", "KeyI", 73, true},
	'J': {"J", "KeyJ", 74, true}, 'K': {"K", "KeyK", 75, true}, 'L': {"L", "KeyL", 76, true},
	'M': {"M", "KeyM", 77, true}, 'N': {"N", "KeyN", 78, true}, 'O': {"O", "KeyO", 79, true},
	'P': {"P", "KeyP", 80, true}, 'Q': {"Q", "KeyQ", 81, true}, 'R': {"R", "KeyR", 82, true},
	'S': {"S", "KeyS", 83, true}, 'T': {"T", "KeyT", 84, true}, 'U': {"U", "KeyU", 85, true},
	'V': {"V", "KeyV", 86, true}, 'W': {"W", "KeyW", 87, true}, 'X': {"X", "KeyX", 88, true},
	'Y': {"Y", "KeyY", 89, true}, 'Z': {"Z", "KeyZ", 90, true},
	'0': {"0", "Digit0", 48, false}, '1': {"1", "Digit1", 49, false}, '2': {"2", "Digit2", 50, false},
	'3': {"3", "Digit3", 51, false}, '4': {"4", "Digit4", 52, false}, '5': {"5", "Digit5", 53, false},
	'6': {"6", "Digit6", 54, false}, '7': {"7", "Digit7", 55, false}, '8': {"8", "Digit8", 56, false},
	'9': {"9", "Digit9", 57, false},
	'@': {"@", "Digit2", 50, true}, '#': {"#", "Digit3", 51, true}, '$': {"$", "Digit4", 52, true},
	'%': {"%", "Digit5", 53, true}, '^': {"^", "Digit6", 54, true}, '&': {"&", "Digit7", 55, true},
	'*': {"*", "Digit8", 56, true}, '(': {"(", "Digit9", 57, true}, ')': {")", "Digit0", 48, true},
	'!': {"!", "Digit1", 49, true},
	'-': {"-", "Minus", 189, false}, '_': {"_", "Minus", 189, true},
	'=': {"=", "Equal", 187, false}, '+': {"+", "Equal", 187, true},
	'.': {".", "Period", 190, false}, ',': {",", "Comma", 188, false},
	'/': {"/", "Slash", 191, false}, '?': {"?", "Slash", 191, true},
	';': {";", "Semicolon", 186, false}, ':': {":", "Semicolon", 186, true},
	'\'': {"'", "Quote", 222, false}, '"': {"\"", "Quote", 222, true},
	'[': {"[", "BracketLeft", 219, false}, ']': {"]", "BracketRight", 221, false},
	'{': {"{", "BracketLeft", 219, true}, '}': {"}", "BracketRight", 221, true},
	'\\': {"\\", "Backslash", 220, false}, '|': {"|", "Backslash", 220, true},
	'`': {"`", "Backquote", 192, false}, '~': {"~", "Backquote", 192, true},
	' ': {" ", "Space", 32, false},
}

// Common letter pairs that humans type faster (burst typing)
var fastPairs = map[string]bool{
	"th": true, "he": true, "in": true, "er": true, "an": true,
	"re": true, "on": true, "es": true, "ed": true, "en": true,
	"at": true, "to": true, "it": true, "or": true, "st": true,
	"nd": true, "ng": true, "al": true, "te": true, "is": true,
	"ou": true, "ar": true, "se": true, "le": true, "co": true,
	"ma": true, "il": true, "om": true, "ai": true,
}

// Special chars that cause humans to hesitate
var slowChars = map[rune]bool{
	'@': true, '.': true, '-': true, '_': true, '#': true,
	'$': true, '!': true, '+': true, '&': true, '/': true,
}

// QWERTY adjacency map for typo simulation
var qwertyAdjacent = map[rune][]rune{
	'a': {'s', 'q', 'w', 'z'}, 'b': {'v', 'g', 'h', 'n'}, 'c': {'x', 'd', 'f', 'v'},
	'd': {'s', 'e', 'r', 'f', 'c', 'x'}, 'e': {'w', 'r', 'd', 's'}, 'f': {'d', 'r', 't', 'g', 'v', 'c'},
	'g': {'f', 't', 'y', 'h', 'b', 'v'}, 'h': {'g', 'y', 'u', 'j', 'n', 'b'}, 'i': {'u', 'o', 'k', 'j'},
	'j': {'h', 'u', 'i', 'k', 'm', 'n'}, 'k': {'j', 'i', 'o', 'l', 'm'}, 'l': {'k', 'o', 'p'},
	'm': {'n', 'j', 'k'}, 'n': {'b', 'h', 'j', 'm'}, 'o': {'i', 'p', 'l', 'k'},
	'p': {'o', 'l'}, 'q': {'w', 'a'}, 'r': {'e', 't', 'f', 'd'},
	's': {'a', 'w', 'e', 'd', 'x', 'z'}, 't': {'r', 'y', 'g', 'f'}, 'u': {'y', 'i', 'j', 'h'},
	'v': {'c', 'f', 'g', 'b'}, 'w': {'q', 'e', 's', 'a'}, 'x': {'z', 's', 'd', 'c'},
	'y': {'t', 'u', 'h', 'g'}, 'z': {'a', 's', 'x'},
	'0': {'9'}, '1': {'2'}, '2': {'1', '3'}, '3': {'2', '4'}, '4': {'3', '5'},
	'5': {'4', '6'}, '6': {'5', '7'}, '7': {'6', '8'}, '8': {'7', '9'}, '9': {'8', '0'},
}

// --- CDP keystroke helpers ---

// dispatchCharEvent sends a full keyDown/char/keyUp sequence for a single character.
func dispatchCharEvent(page *rod.Page, ch rune) {
	ki, hasKey := keyMap[ch]
	if hasKey {
		modifiers := 0
		if ki.Shift {
			modifiers = 8
			proto.InputDispatchKeyEvent{
				Type: proto.InputDispatchKeyEventTypeKeyDown, Key: "Shift", Code: "ShiftLeft",
				Modifiers: 8, WindowsVirtualKeyCode: 16,
			}.Call(page)
		}
		proto.InputDispatchKeyEvent{
			Type: proto.InputDispatchKeyEventTypeRawKeyDown, Key: ki.Key, Code: ki.Code,
			Modifiers: modifiers, WindowsVirtualKeyCode: ki.WindowsVirtualKeyCode,
		}.Call(page)
		proto.InputDispatchKeyEvent{
			Type: proto.InputDispatchKeyEventTypeChar, Key: ki.Key, Text: string(ch),
			Modifiers: modifiers,
		}.Call(page)
		proto.InputDispatchKeyEvent{
			Type: proto.InputDispatchKeyEventTypeKeyUp, Key: ki.Key, Code: ki.Code,
			Modifiers: modifiers, WindowsVirtualKeyCode: ki.WindowsVirtualKeyCode,
		}.Call(page)
		if ki.Shift {
			proto.InputDispatchKeyEvent{
				Type: proto.InputDispatchKeyEventTypeKeyUp, Key: "Shift", Code: "ShiftLeft",
				WindowsVirtualKeyCode: 16,
			}.Call(page)
		}
	} else {
		proto.InputDispatchKeyEvent{
			Type: proto.InputDispatchKeyEventTypeChar, Text: string(ch),
		}.Call(page)
	}
}

// dispatchBackspace sends a Backspace keyDown/keyUp sequence.
func dispatchBackspace(page *rod.Page) {
	proto.InputDispatchKeyEvent{
		Type: proto.InputDispatchKeyEventTypeRawKeyDown, Key: "Backspace", Code: "Backspace",
		WindowsVirtualKeyCode: 8,
	}.Call(page)
	proto.InputDispatchKeyEvent{
		Type: proto.InputDispatchKeyEventTypeKeyUp, Key: "Backspace", Code: "Backspace",
		WindowsVirtualKeyCode: 8,
	}.Call(page)
}

// --- Tab cleanup ---

// cleanupBrowserTabs closes all browser tabs except keepPage, then navigates keepPage to about:blank.
// This removes Aloha welcome pages or any other tabs the browser opened on launch.
func cleanupBrowserTabs(browser *rod.Browser, keepPage *rod.Page) {
	// Wait for landing pages to fully load
	time.Sleep(time.Duration(1500+rand.Intn(1000)) * time.Millisecond)

	keepTarget := keepPage.TargetID
	if pages, err := browser.Pages(); err == nil {
		for _, p := range pages {
			if p.TargetID != keepTarget {
				info, iErr := p.Info()
				if iErr == nil && info != nil {
					fmt.Printf("[TabCleanup] Closing extra tab: %s\n", info.URL)
				}
				func() {
					defer func() { recover() }()
					p.Close()
				}()
			}
		}
	}

	time.Sleep(time.Duration(200+rand.Intn(300)) * time.Millisecond)

	// Navigate to blank so no JS/network runs before stealth injection
	if err := keepPage.Timeout(5 * time.Second).Navigate("about:blank"); err != nil {
		fmt.Printf("[TabCleanup] Warning: about:blank navigation failed: %v\n", err)
	}

	time.Sleep(time.Duration(300+rand.Intn(500)) * time.Millisecond)
}

// --- Typo burst model ---

type typoBurst struct {
	position  int
	wrongKeys []rune
}

// planTypoBursts decides where to insert realistic typo bursts in a string.
// Returns nil if no typos should occur for this session.
func planTypoBursts(runes []rune) []typoBurst {
	if len(runes) < 6 {
		return nil
	}

	// 75% chance of having typos
	roll := rand.Float64()
	if roll >= 0.75 {
		fmt.Printf("[Typo] Skipped (dice=%.2f >= 0.75, len=%d)\n", roll, len(runes))
		return nil
	}

	// Determine valid position range
	startPos := 2
	endPos := len(runes) - 1

	// For emails, keep typos before the @ symbol
	atIdx := -1
	for i, ch := range runes {
		if ch == '@' {
			atIdx = i
			break
		}
	}
	if atIdx > 0 {
		endPos = atIdx - 1
	} else {
		// Non-email: middle 70%
		startPos = len(runes) * 15 / 100
		endPos = len(runes) * 85 / 100
		if startPos < 2 {
			startPos = 2
		}
	}

	if endPos <= startPos+1 {
		return nil
	}

	// 1-2 bursts (2nd only if string is long enough)
	numBursts := 1
	if len(runes) > 12 && rand.Float64() < 0.40 {
		numBursts = 2
	}

	var bursts []typoBurst
	for b := 0; b < numBursts; b++ {
		pos := startPos + rand.Intn(endPos-startPos)

		// Ensure min 5 chars between burst positions
		tooClose := false
		for _, existing := range bursts {
			if abs(pos-existing.position) < 5 {
				tooClose = true
				break
			}
		}
		if tooClose {
			continue
		}

		// Generate 2-4 wrong characters from QWERTY adjacency of intended chars
		burstLen := 2 + rand.Intn(3) // 2-4
		if pos+burstLen > len(runes) {
			burstLen = len(runes) - pos
		}
		if atIdx > 0 && pos+burstLen > atIdx {
			burstLen = atIdx - pos
		}
		if burstLen < 2 {
			continue
		}

		var wrongKeys []rune
		for k := 0; k < burstLen; k++ {
			intended := unicode.ToLower(runes[pos+k])
			if adj, ok := qwertyAdjacent[intended]; ok && len(adj) > 0 {
				wrongKeys = append(wrongKeys, adj[rand.Intn(len(adj))])
			} else {
				// No adjacency data — just skip this char in burst
				wrongKeys = append(wrongKeys, intended)
			}
		}

		bursts = append(bursts, typoBurst{position: pos, wrongKeys: wrongKeys})
	}

	if len(bursts) > 0 {
		positions := make([]int, len(bursts))
		for i, b := range bursts {
			positions[i] = b.position
		}
		fmt.Printf("[Typo] Planned %d burst(s): positions %v\n", len(bursts), positions)
	}

	return bursts
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}

// humanType types text into an element character-by-character with realistic timing.
// Dispatches keyDown/char/keyUp CDP events per character (not MustInput bulk paste).
// Uses session-random speed parameters, segment-based variation, and burst typo model.
func humanType(page *rod.Page, el *rod.Element, text string) error {
	// Click to focus the element
	if err := humanClick(page, el); err != nil {
		// Fallback: try basic click + focus
		if clickErr := el.Click(proto.InputMouseButtonLeft, 1); clickErr != nil {
			return fmt.Errorf("humanType: click fallback failed: %w", clickErr)
		}
	}
	time.Sleep(time.Duration(100+rand.Intn(100)) * time.Millisecond)

	// Select all + delete to clear field
	proto.InputDispatchKeyEvent{
		Type: proto.InputDispatchKeyEventTypeKeyDown, Key: "a", Code: "KeyA",
		Modifiers: 2, WindowsVirtualKeyCode: 65,
	}.Call(page)
	proto.InputDispatchKeyEvent{
		Type: proto.InputDispatchKeyEventTypeKeyUp, Key: "a", Code: "KeyA",
		Modifiers: 2, WindowsVirtualKeyCode: 65,
	}.Call(page)
	time.Sleep(time.Duration(30+rand.Intn(50)) * time.Millisecond)
	dispatchBackspace(page)
	time.Sleep(time.Duration(50+rand.Intn(80)) * time.Millisecond)

	runes := []rune(text)
	fmt.Printf("[HumanType] Typing %d chars\n", len(runes))

	// --- Session-level speed parameters ---
	sessionBaseMin := 40 + rand.Intn(30)   // 40-70ms floor
	sessionBaseRange := 60 + rand.Intn(50) // 60-110ms range

	// --- Segment-based speed multipliers ---
	numSegments := 2 + rand.Intn(3) // 2-4 segments
	segmentLen := len(runes) / numSegments
	if segmentLen < 1 {
		segmentLen = 1
	}
	segmentMultipliers := make([]float64, numSegments)
	for s := 0; s < numSegments; s++ {
		segmentMultipliers[s] = 0.7 + rand.Float64()*0.6 // 0.7 - 1.3
	}

	// For emails: domain segment (after @) gets muscle-memory speed
	atIdx := -1
	for i, ch := range runes {
		if ch == '@' {
			atIdx = i
			break
		}
	}
	if atIdx > 0 {
		domainSegment := atIdx / segmentLen
		if domainSegment >= numSegments {
			domainSegment = numSegments - 1
		}
		// All segments from @ onward get muscle-memory speed
		for s := domainSegment; s < numSegments; s++ {
			segmentMultipliers[s] = 0.65 + rand.Float64()*0.20 // 0.65-0.85
		}
	}

	// --- Plan typo bursts ---
	bursts := planTypoBursts(runes)
	fmt.Printf("[HumanType] Typo bursts planned: %d\n", len(bursts))
	burstMap := make(map[int]*typoBurst)
	for i := range bursts {
		burstMap[bursts[i].position] = &bursts[i]
	}

	// --- Type each character ---
	carefulCharsRemaining := 0

	for i, ch := range runes {
		// Check for typo burst at this position
		if burst, ok := burstMap[i]; ok {
			fmt.Printf("[Typo] BURST at pos %d: typing %q then backspacing %d\n", i, string(burst.wrongKeys), len(burst.wrongKeys))
			// Type wrong characters fast (30-60ms each)
			for _, wrongCh := range burst.wrongKeys {
				dispatchCharEvent(page, wrongCh)
				time.Sleep(time.Duration(30+rand.Intn(30)) * time.Millisecond)
			}

			// Recognition pause: 300-600ms
			time.Sleep(time.Duration(300+rand.Intn(300)) * time.Millisecond)

			// Backspace all wrong chars (60-100ms each)
			for range burst.wrongKeys {
				dispatchBackspace(page)
				time.Sleep(time.Duration(60+rand.Intn(40)) * time.Millisecond)
			}

			// Re-orientation pause: 150-400ms
			time.Sleep(time.Duration(150+rand.Intn(250)) * time.Millisecond)

			// Slow down next 2-3 chars
			carefulCharsRemaining = 2 + rand.Intn(2)
		}

		// Calculate inter-key delay
		delay := float64(sessionBaseMin + rand.Intn(sessionBaseRange))

		// Segment multiplier
		seg := i / segmentLen
		if seg >= numSegments {
			seg = numSegments - 1
		}
		delay *= segmentMultipliers[seg]

		// Fast pair burst: ×0.65
		if i > 0 {
			pair := strings.ToLower(string([]rune{runes[i-1], ch}))
			if fastPairs[pair] {
				delay *= 0.65
			}
		}

		// @ symbol: dedicated large hesitation
		if ch == '@' {
			delay += float64(150 + rand.Intn(200))
		} else if slowChars[ch] {
			delay += float64(60 + rand.Intn(100))
		}

		// Micro-pause: 5% chance
		if rand.Float64() < 0.05 {
			delay += float64(200 + rand.Intn(200))
		}

		// Post-typo careful typing
		if carefulCharsRemaining > 0 {
			delay += float64(30 + rand.Intn(20))
			carefulCharsRemaining--
		}

		// Fatigue: logarithmic
		delay += math.Log(float64(i+1)) * 2.0

		// Floor
		if delay < 25 {
			delay = 25
		}

		// Dispatch the correct character
		dispatchCharEvent(page, ch)

		time.Sleep(time.Duration(delay) * time.Millisecond)
	}

	// Post-typing pause
	time.Sleep(time.Duration(200+rand.Intn(200)) * time.Millisecond)
	return nil
}

// --- Bezier curve mouse movement ---

type point struct {
	x, y float64
}

// cubicBezier evaluates a cubic Bezier curve at parameter t (0..1)
func cubicBezier(t float64, p0, p1, p2, p3 point) point {
	u := 1.0 - t
	return point{
		x: u*u*u*p0.x + 3*u*u*t*p1.x + 3*u*t*t*p2.x + t*t*t*p3.x,
		y: u*u*u*p0.y + 3*u*u*t*p1.y + 3*u*t*t*p2.y + t*t*t*p3.y,
	}
}

// easeOutQuad: t' = 1 - (1-t)^2  — fast start, slow finish
func easeOutQuad(t float64) float64 {
	return 1 - (1-t)*(1-t)
}

// generateBezierPath creates a curved mouse path between two points
func generateBezierPath(from, to point) []point {
	dist := math.Sqrt((to.x-from.x)*(to.x-from.x) + (to.y-from.y)*(to.y-from.y))

	// Control point offset scales with distance (like Camoufox)
	offsetScale := math.Min(dist*0.3, 150)
	if offsetScale < 20 {
		offsetScale = 20
	}

	// Perpendicular direction for control point offsets
	dx := to.x - from.x
	dy := to.y - from.y
	perpX := -dy / (dist + 0.001)
	perpY := dx / (dist + 0.001)

	// Two random control points offset perpendicular to the straight line
	cp1Offset := (rand.Float64()*2 - 1) * offsetScale
	cp2Offset := (rand.Float64()*2 - 1) * offsetScale

	cp1 := point{
		x: from.x + dx*0.25 + perpX*cp1Offset,
		y: from.y + dy*0.25 + perpY*cp1Offset,
	}
	cp2 := point{
		x: from.x + dx*0.75 + perpX*cp2Offset,
		y: from.y + dy*0.75 + perpY*cp2Offset,
	}

	// Generate 15-30 intermediate points along the curve
	numPoints := 15 + rand.Intn(16)
	path := make([]point, numPoints)
	for i := 0; i < numPoints; i++ {
		// Use easeOutQuad for natural deceleration near target
		t := float64(i) / float64(numPoints-1)
		easedT := easeOutQuad(t)
		p := cubicBezier(easedT, from, cp1, cp2, to)

		// Add jitter: ±1-3px Gaussian-like noise
		jitterX := (rand.NormFloat64() * 1.5)
		jitterY := (rand.NormFloat64() * 1.5)
		// Reduce jitter near the target
		jitterScale := 1.0 - t*0.8
		p.x += jitterX * jitterScale
		p.y += jitterY * jitterScale

		path[i] = p
	}

	return path
}

// humanInputState tracks per-page mouse position to avoid cross-goroutine data races.
// Each browser session should create its own state via newHumanInputState().
// For simplicity, we use a sync.Map keyed by page pointer to store per-page state,
// so the function signatures stay simple (no extra parameter threading needed).
var pageMousePos sync.Map // map[*rod.Page]*point

func getMousePos(page *rod.Page) point {
	if v, ok := pageMousePos.Load(page); ok {
		return *v.(*point)
	}
	return point{x: 0, y: 0}
}

func setMousePos(page *rod.Page, p point) {
	pageMousePos.Store(page, &p)
}

// humanClickRetry wraps humanClick with retries and re-scrolling for critical clicks.
func humanClickRetry(page *rod.Page, el *rod.Element, maxRetries int) error {
	var lastErr error
	for i := 0; i < maxRetries; i++ {
		if i > 0 {
			fmt.Printf("[humanClick] retry %d/%d\n", i+1, maxRetries)
			time.Sleep(time.Duration(500+rand.Intn(500)) * time.Millisecond)
			// Re-scroll in case page shifted
			if scrollErr := el.ScrollIntoView(); scrollErr != nil {
				fmt.Printf("[humanClick] retry ScrollIntoView failed: %v\n", scrollErr)
			}
		}
		lastErr = humanClick(page, el)
		if lastErr == nil {
			return nil
		}
		fmt.Printf("[humanClick] attempt %d failed: %v\n", i+1, lastErr)
	}
	return lastErr
}

// humanClick moves the mouse along a Bezier curve to the element and clicks.
func humanClick(page *rod.Page, el *rod.Element) error {
	// Ensure element is visible in viewport before reading coordinates
	if err := el.ScrollIntoView(); err != nil {
		return fmt.Errorf("humanClick: ScrollIntoView failed: %w", err)
	}

	// Log element tag/id for traceability
	tag, _ := el.Eval(`() => this.tagName + (this.id ? '#'+this.id : '')`)
	if tag != nil {
		fmt.Printf("[humanClick] clicking %s\n", tag.Value.Str())
	}

	// Get element bounding box
	shape, err := el.Shape()
	if err != nil || shape == nil || len(shape.Quads) == 0 {
		// Fallback: hover then click
		if hoverErr := el.Hover(); hoverErr != nil {
			return fmt.Errorf("humanClick: hover fallback failed: %w", hoverErr)
		}
		time.Sleep(time.Duration(50+rand.Intn(100)) * time.Millisecond)
		return el.Click(proto.InputMouseButtonLeft, 1)
	}

	// Calculate element bounds from the first quad
	quad := shape.Quads[0]
	// Quad is 8 floats: [x1,y1, x2,y2, x3,y3, x4,y4]
	minX, maxX := quad[0], quad[0]
	minY, maxY := quad[1], quad[1]
	for i := 2; i < 8; i += 2 {
		if quad[i] < minX {
			minX = quad[i]
		}
		if quad[i] > maxX {
			maxX = quad[i]
		}
		if quad[i+1] < minY {
			minY = quad[i+1]
		}
		if quad[i+1] > maxY {
			maxY = quad[i+1]
		}
	}

	fmt.Printf("[humanClick] element bounds: (%.0f,%.0f)-(%.0f,%.0f)\n",
		minX, minY, maxX, maxY)

	// Pick a random target within 30-70% of element bounds (not dead center)
	targetX := minX + (maxX-minX)*(0.3+rand.Float64()*0.4)
	targetY := minY + (maxY-minY)*(0.3+rand.Float64()*0.4)

	// Generate curved path from current mouse position
	path := generateBezierPath(getMousePos(page), point{x: targetX, y: targetY})

	// Move along the path with eased timing
	for i, p := range path {
		// Delay: shorter at start (acceleration), longer at end (deceleration)
		t := float64(i) / float64(len(path))
		delay := 5 + int(15*t) + rand.Intn(3) // 5-20ms range, slower near end

		proto.InputDispatchMouseEvent{
			Type:        proto.InputDispatchMouseEventTypeMouseMoved,
			X:           p.x,
			Y:           p.y,
			PointerType: proto.InputDispatchMouseEventPointerTypeMouse,
		}.Call(page)

		time.Sleep(time.Duration(delay) * time.Millisecond)
	}

	// Update tracked position
	setMousePos(page, point{x: targetX, y: targetY})

	// Emit mouseenter + mouseover DOM events (Shape expects these before click)
	page.Eval(`(x, y) => {
		var el = document.elementFromPoint(x, y);
		if (el) {
			el.dispatchEvent(new MouseEvent('mouseenter', {bubbles: false, clientX: x, clientY: y}));
			el.dispatchEvent(new MouseEvent('mouseover', {bubbles: true, clientX: x, clientY: y}));
		}
	}`, targetX, targetY)

	// Pre-click pause (human reaction time)
	time.Sleep(time.Duration(50+rand.Intn(100)) * time.Millisecond)

	// Click with pointer events (PointerType ensures pointerdown/pointerup fire)
	proto.InputDispatchMouseEvent{
		Type:        proto.InputDispatchMouseEventTypeMousePressed,
		X:           targetX,
		Y:           targetY,
		Button:      proto.InputMouseButtonLeft,
		ClickCount:  1,
		PointerType: proto.InputDispatchMouseEventPointerTypeMouse,
	}.Call(page)

	time.Sleep(time.Duration(40+rand.Intn(60)) * time.Millisecond)

	proto.InputDispatchMouseEvent{
		Type:        proto.InputDispatchMouseEventTypeMouseReleased,
		X:           targetX,
		Y:           targetY,
		Button:      proto.InputMouseButtonLeft,
		ClickCount:  1,
		PointerType: proto.InputDispatchMouseEventPointerTypeMouse,
	}.Call(page)

	// Post-click pause
	time.Sleep(time.Duration(50+rand.Intn(70)) * time.Millisecond)
	return nil
}

// humanDelay adds a random human-like pause at natural break points.
func humanDelay(kind string) {
	switch kind {
	case "short":
		time.Sleep(time.Duration(300+rand.Intn(500)) * time.Millisecond)
	case "medium":
		time.Sleep(time.Duration(800+rand.Intn(700)) * time.Millisecond)
	case "long":
		time.Sleep(time.Duration(1500+rand.Intn(1500)) * time.Millisecond)
	default:
		time.Sleep(time.Duration(300+rand.Intn(500)) * time.Millisecond)
	}
}

// idleMouseDrift simulates small natural hand micro-movements between actions.
// Moves the mouse 20-80px in a random direction using a Bezier path.
func idleMouseDrift(page *rod.Page) {
	cur := getMousePos(page)

	// Random drift: 20-80px in a random direction
	angle := rand.Float64() * 2 * math.Pi
	dist := 20 + rand.Float64()*60
	targetX := cur.x + math.Cos(angle)*dist
	targetY := cur.y + math.Sin(angle)*dist

	// Clamp to reasonable viewport bounds
	if targetX < 10 {
		targetX = 10
	}
	if targetY < 10 {
		targetY = 10
	}
	if targetX > 1400 {
		targetX = 1400
	}
	if targetY > 900 {
		targetY = 900
	}

	path := generateBezierPath(cur, point{x: targetX, y: targetY})
	for j, p := range path {
		delay := 6 + int(10*float64(j)/float64(len(path))) + rand.Intn(3)
		proto.InputDispatchMouseEvent{
			Type:        proto.InputDispatchMouseEventTypeMouseMoved,
			X:           p.x,
			Y:           p.y,
			PointerType: proto.InputDispatchMouseEventPointerTypeMouse,
		}.Call(page)
		time.Sleep(time.Duration(delay) * time.Millisecond)
	}
	setMousePos(page, point{x: targetX, y: targetY})
}

// warmupMouseMovement simulates idle browsing mouse movement before form interaction.
// Establishes a movement baseline so the first real click doesn't come from 0,0.
func warmupMouseMovement(page *rod.Page) error {
	// Get page dimensions (approximate)
	pageW := 1200.0
	pageH := 800.0
	dims, evalErr := page.Eval(`() => ({ w: window.innerWidth, h: window.innerHeight })`)
	if evalErr == nil && dims != nil && dims.Value.Get("w").Num() > 100 {
		pageW = dims.Value.Get("w").Num()
		pageH = dims.Value.Get("h").Num()
	}

	// 2-4 random movements across different quadrants
	numMoves := 2 + rand.Intn(3)
	for i := 0; i < numMoves; i++ {
		// Pick a random target in a different quadrant each time
		targetX := rand.Float64() * pageW
		targetY := rand.Float64() * pageH

		path := generateBezierPath(getMousePos(page), point{x: targetX, y: targetY})
		for j, p := range path {
			delay := 5 + int(12*float64(j)/float64(len(path))) + rand.Intn(3)
			proto.InputDispatchMouseEvent{
				Type:        proto.InputDispatchMouseEventTypeMouseMoved,
				X:           p.x,
				Y:           p.y,
				PointerType: proto.InputDispatchMouseEventPointerTypeMouse,
			}.Call(page)
			time.Sleep(time.Duration(delay) * time.Millisecond)
		}

		setMousePos(page, point{x: targetX, y: targetY})
		time.Sleep(time.Duration(200+rand.Intn(300)) * time.Millisecond)
	}

	fmt.Printf("[HumanInput] Warmup: %d mouse movements completed\n", numMoves)
	return nil
}

// humanFidget simulates 3-8 seconds of random confused-human page interaction.
// Used after Shape blocks to make retries look like a real person poking around.
func humanFidget(page *rod.Page) {
	numActions := 2 + rand.Intn(3) // 2-4 actions
	for i := 0; i < numActions; i++ {
		action := rand.Intn(5)
		switch action {
		case 0: // Scroll down random amount, pause, scroll back partially
			scrollPx := 100 + rand.Float64()*300
			fmt.Printf("[OTP Browser] Fidgeting: scroll down %.0fpx...\n", scrollPx)
			page.Mouse.Scroll(0, scrollPx, 5)
			time.Sleep(time.Duration(600+rand.Intn(1000)) * time.Millisecond)
			backPx := -(scrollPx * (0.3 + rand.Float64()*0.5))
			page.Mouse.Scroll(0, backPx, 5)

		case 1: // Click empty space on the page body
			x := 200 + rand.Float64()*800
			y := 150 + rand.Float64()*400
			fmt.Printf("[OTP Browser] Fidgeting: clicking empty space at (%.0f, %.0f)...\n", x, y)
			path := generateBezierPath(getMousePos(page), point{x: x, y: y})
			for _, p := range path {
				proto.InputDispatchMouseEvent{
					Type: proto.InputDispatchMouseEventTypeMouseMoved, X: p.x, Y: p.y,
					PointerType: proto.InputDispatchMouseEventPointerTypeMouse,
				}.Call(page)
				time.Sleep(time.Duration(5+rand.Intn(10)) * time.Millisecond)
			}
			setMousePos(page, point{x: x, y: y})
			proto.InputDispatchMouseEvent{
				Type: proto.InputDispatchMouseEventTypeMousePressed, X: x, Y: y,
				Button: proto.InputMouseButtonLeft, ClickCount: 1,
				PointerType: proto.InputDispatchMouseEventPointerTypeMouse,
			}.Call(page)
			time.Sleep(time.Duration(40+rand.Intn(60)) * time.Millisecond)
			proto.InputDispatchMouseEvent{
				Type: proto.InputDispatchMouseEventTypeMouseReleased, X: x, Y: y,
				Button: proto.InputMouseButtonLeft, ClickCount: 1,
				PointerType: proto.InputDispatchMouseEventPointerTypeMouse,
			}.Call(page)

		case 2: // Mouse wander via Bezier curve
			cur := getMousePos(page)
			targetX := 100 + rand.Float64()*1000
			targetY := 100 + rand.Float64()*600
			path := generateBezierPath(cur, point{x: targetX, y: targetY})
			for _, p := range path {
				proto.InputDispatchMouseEvent{
					Type: proto.InputDispatchMouseEventTypeMouseMoved, X: p.x, Y: p.y,
					PointerType: proto.InputDispatchMouseEventPointerTypeMouse,
				}.Call(page)
				time.Sleep(time.Duration(6+rand.Intn(8)) * time.Millisecond)
			}
			setMousePos(page, point{x: targetX, y: targetY})

		case 3: // Idle drift
			idleMouseDrift(page)

		case 4: // Read pause — just wait
			wait := 1000 + rand.Intn(2000)
			fmt.Printf("[OTP Browser] Fidgeting: read pause %dms...\n", wait)
			time.Sleep(time.Duration(wait) * time.Millisecond)
		}

		// Inter-action delay
		time.Sleep(time.Duration(500+rand.Intn(1500)) * time.Millisecond)
	}
}

// preInteractionScroll simulates a human quickly scanning the page before interacting.
// Scrolls down 100-300px, pauses, scrolls back up, pauses.
func preInteractionScroll(page *rod.Page) {
	downDelta := 100.0 + rand.Float64()*200.0
	page.Mouse.Scroll(0, downDelta, 5)
	time.Sleep(time.Duration(600+rand.Intn(800)) * time.Millisecond)
	upDelta := -(downDelta * (0.9 + rand.Float64()*0.2)) // scroll back ~same amount
	page.Mouse.Scroll(0, upDelta, 5)
	time.Sleep(time.Duration(300+rand.Intn(400)) * time.Millisecond)
	fmt.Printf("[HumanInput] Pre-interaction scroll: down %.0f, up %.0f\n", downDelta, -upDelta)
}

package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// InputEvent represents one unified keyboard or pointer event.
type InputEvent struct {
	Kind  string // "key" | "click" | "move"
	Key   string // "up" | "down" | "left" | "right" | "enter" | "tab" | "shift-tab" | "esc" | "backspace" | "space" | printable
	X, Y  int
}

const (
	evKey = 0x01
	evRel = 0x02
	evAbs = 0x03

	keyEsc        = 1
	keyBackspace  = 14
	keyTab        = 15
	keyEnter      = 28
	keyLeftShift  = 42
	keyRightShift = 54
	keyCapsLock   = 58
	keyKpEnter    = 96
	keyUp         = 103
	keyPageUp     = 104
	keyLeft       = 105
	keyRight      = 106
	keyDown       = 108
	keyPageDown   = 109
	keyDelete     = 111
	btnLeft       = 272
	btnTouch      = 330

	relX     = 0
	relY     = 1
	relWheel = 8

	absX   = 0
	absY   = 1
	absMTX = 53
	absMTY = 54
)

var keyCharMap = map[uint16]rune{
	2: '1', 3: '2', 4: '3', 5: '4', 6: '5', 7: '6', 8: '7', 9: '8', 10: '9', 11: '0',
	12: '-', 13: '=', 16: 'q', 17: 'w', 18: 'e', 19: 'r', 20: 't', 21: 'y', 22: 'u',
	23: 'i', 24: 'o', 25: 'p', 26: '[', 27: ']', 30: 'a', 31: 's', 32: 'd', 33: 'f',
	34: 'g', 35: 'h', 36: 'j', 37: 'k', 38: 'l', 39: ';', 40: '\'', 41: '`', 43: '\\',
	44: 'z', 45: 'x', 46: 'c', 47: 'v', 48: 'b', 49: 'n', 50: 'm', 51: ',', 52: '.',
	53: '/', 57: ' ',
}

var keyShiftMap = map[uint16]rune{
	2: '!', 3: '@', 4: '#', 5: '$', 6: '%', 7: '^', 8: '&', 9: '*', 10: '(', 11: ')',
	12: '_', 13: '+', 16: 'Q', 17: 'W', 18: 'E', 19: 'R', 20: 'T', 21: 'Y', 22: 'U',
	23: 'I', 24: 'O', 25: 'P', 26: '{', 27: '}', 30: 'A', 31: 'S', 32: 'D', 33: 'F',
	34: 'G', 35: 'H', 36: 'J', 37: 'K', 38: 'L', 39: ':', 40: '"', 41: '~', 43: '|',
	44: 'Z', 45: 'X', 46: 'C', 47: 'V', 48: 'B', 49: 'N', 50: 'M', 51: '<', 52: '>',
	53: '?', 57: ' ',
}

// InputManager listens on all /dev/input/event* devices (keyboard + EV_REL mice + EV_ABS VMMouse/tablet/touchpad).
type InputManager struct {
	Events     chan InputEvent
	mu         sync.Mutex
	curX       int
	curY       int
	maxW       int
	maxH       int
	shiftDown  bool
	capsLock   bool
	lastMoveAt time.Time
	files      []*os.File
	stop       chan struct{}
}

// StartInput opens available Linux evdev devices non-fatal (headless systems stay safe).
func StartInput(maxW, maxH int) *InputManager {
	im := &InputManager{
		Events: make(chan InputEvent, 128),
		curX:   maxW / 2,
		curY:   maxH / 2,
		maxW:   maxW,
		maxH:   maxH,
		stop:   make(chan struct{}),
	}
	devs, _ := filepath.Glob("/dev/input/event*")
	for _, p := range devs {
		f, err := os.Open(p)
		if err != nil {
			continue
		}
		im.files = append(im.files, f)
		go im.readLoop(f)
	}
	return im
}

// Cursor returns current software pointer position.
func (im *InputManager) Cursor() (int, int) {
	im.mu.Lock()
	defer im.mu.Unlock()
	return im.curX, im.curY
}

// Close closes evdev file handles.
func (im *InputManager) Close() {
	select {
	case <-im.stop:
		return
	default:
		close(im.stop)
	}
	for _, f := range im.files {
		_ = f.Close()
	}
}

func (im *InputManager) emit(ev InputEvent) {
	select {
	case im.Events <- ev:
	default:
		// If saturated by mouse moves, drop oldest move only
		if ev.Kind == "click" || ev.Kind == "key" {
			select {
			case <-im.Events:
			default:
			}
			select {
			case im.Events <- ev:
			default:
			}
		}
	}
}

func (im *InputManager) emitMove(cx, cy int) {
	im.mu.Lock()
	now := time.Now()
	// Coalesce high-frequency VMMouse/USB polling to ~60 Hz so software fb0 never lags
	if now.Sub(im.lastMoveAt) < 16*time.Millisecond {
		im.mu.Unlock()
		return
	}
	im.lastMoveAt = now
	im.mu.Unlock()
	im.emit(InputEvent{Kind: "move", X: cx, Y: cy})
}

func mapAbs(val, minV, maxV int32, span int) int {
	if maxV <= minV || span <= 1 {
		return 0
	}
	if val < minV {
		val = minV
	}
	if val > maxV {
		val = maxV
	}
	return int(int64(val-minV) * int64(span-1) / int64(maxV-minV))
}

func touchpadDelta(cur, prev int32, hasPrev bool, span int32, screenDim int) (int, bool) {
	if !hasPrev || span <= 0 {
		return 0, true
	}
	d := int(float64(cur-prev) * float64(screenDim) / float64(span) * 1.35)
	if d > 120 {
		d = 120
	} else if d < -120 {
		d = -120
	}
	return d, true
}

func (im *InputManager) readLoop(f *os.File) {
	// Detect laptop touchpads (ALPS/Synaptics) vs absolute VM tablets (VMMouse/usb-tablet)
	isPad := isTouchpadDevice(f)
	minX, maxX, hasAbsX := getAbsRange(f, absX)
	minY, maxY, hasAbsY := getAbsRange(f, absY)
	if !hasAbsX {
		minX, maxX, hasAbsX = getAbsRange(f, absMTX)
	}
	if !hasAbsY {
		minY, maxY, hasAbsY = getAbsRange(f, absMTY)
	}
	var prevPX, prevPY int32
	hasPX, hasPY := false, false
	spanX, spanY := maxX-minX, maxY-minY

	// Linux 64-bit struct input_event is 24 bytes: sec(8), usec(8), type(2), code(2), value(4)
	buf := make([]byte, 24)
	for {
		n, err := f.Read(buf)
		if err != nil || n < 24 {
			return
		}
		typ := binary.LittleEndian.Uint16(buf[16:18])
		code := binary.LittleEndian.Uint16(buf[18:20])
		val := int32(binary.LittleEndian.Uint32(buf[20:24]))

		switch typ {
		case evAbs:
			if (code == absX || code == absMTX) && hasAbsX {
				im.mu.Lock()
				if isPad {
					dx, _ := touchpadDelta(val, prevPX, hasPX, spanX, im.maxW)
					prevPX, hasPX = val, true
					im.curX = max(0, min(im.maxW-1, im.curX+dx))
				} else {
					im.curX = mapAbs(val, minX, maxX, im.maxW)
				}
				cx, cy := im.curX, im.curY
				im.mu.Unlock()
				im.emitMove(cx, cy)
			} else if (code == absY || code == absMTY) && hasAbsY {
				im.mu.Lock()
				if isPad {
					dy, _ := touchpadDelta(val, prevPY, hasPY, spanY, im.maxH)
					prevPY, hasPY = val, true
					im.curY = max(0, min(im.maxH-1, im.curY+dy))
				} else {
					im.curY = mapAbs(val, minY, maxY, im.maxH)
				}
				cx, cy := im.curX, im.curY
				im.mu.Unlock()
				im.emitMove(cx, cy)
			}
		case evRel:
			if code == relX || code == relY {
				im.mu.Lock()
				if code == relX {
					im.curX = max(0, min(im.maxW-1, im.curX+int(val)))
				} else {
					im.curY = max(0, min(im.maxH-1, im.curY+int(val)))
				}
				cx, cy := im.curX, im.curY
				im.mu.Unlock()
				im.emitMove(cx, cy)
			} else if code == relWheel && val != 0 {
				dir := "scroll-up"
				if val < 0 {
					dir = "scroll-down"
				}
				im.emit(InputEvent{Kind: "key", Key: dir})
			}
		case evKey:
			if code == keyLeftShift || code == keyRightShift {
				im.mu.Lock()
				im.shiftDown = val != 0
				im.mu.Unlock()
				continue
			}
			if code == keyCapsLock && val == 1 {
				im.mu.Lock()
				im.capsLock = !im.capsLock
				im.mu.Unlock()
				continue
			}
			if code == btnTouch && val == 0 {
				hasPX, hasPY = false, false
				continue
			}
			if val == 0 {
				continue // key release
			}
			if (code == btnLeft || (code == btnTouch && !isPad)) && val == 1 {
				cx, cy := im.Cursor()
				im.emit(InputEvent{Kind: "click", X: cx, Y: cy})
				continue
			}
			switch code {
			case keyUp:
				im.emit(InputEvent{Kind: "key", Key: "up"})
			case keyDown:
				im.emit(InputEvent{Kind: "key", Key: "down"})
			case keyLeft:
				im.emit(InputEvent{Kind: "key", Key: "left"})
			case keyRight:
				im.emit(InputEvent{Kind: "key", Key: "right"})
			case keyPageUp:
				im.emit(InputEvent{Kind: "key", Key: "scroll-up"})
			case keyPageDown:
				im.emit(InputEvent{Kind: "key", Key: "scroll-down"})
			case keyDelete:
				im.emit(InputEvent{Kind: "key", Key: "delete"})
			case keyEnter, keyKpEnter:
				im.emit(InputEvent{Kind: "key", Key: "enter"})
			case keyTab:
				im.mu.Lock()
				sh := im.shiftDown
				im.mu.Unlock()
				if sh {
					im.emit(InputEvent{Kind: "key", Key: "shift-tab"})
				} else {
					im.emit(InputEvent{Kind: "key", Key: "tab"})
				}
			case keyEsc:
				im.emit(InputEvent{Kind: "key", Key: "esc"})
			case keyBackspace:
				im.emit(InputEvent{Kind: "key", Key: "backspace"})
			default:
				im.mu.Lock()
				sh := im.shiftDown
				cl := im.capsLock
				im.mu.Unlock()
				if sh {
					if r, ok := keyShiftMap[code]; ok {
						im.emit(InputEvent{Kind: "key", Key: string(r)})
					}
				} else if r, ok := keyCharMap[code]; ok {
					if cl && r >= 'a' && r <= 'z' {
						r -= 32
					}
					im.emit(InputEvent{Kind: "key", Key: string(r)})
				}
			}
		}
	}
}

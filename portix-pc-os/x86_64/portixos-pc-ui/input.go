package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"sync"
)

// InputEvent represents one unified keyboard or pointer event.
type InputEvent struct {
	Kind  string // "key" | "click" | "move"
	Key   string // "up" | "down" | "left" | "right" | "enter" | "tab" | "esc" | "backspace" | "1".."6" | printable
	X, Y  int
}

const (
	evKey = 0x01
	evRel = 0x02

	keyEsc       = 1
	keyBackspace = 14
	keyTab       = 15
	keyEnter     = 28
	keyUp        = 103
	keyLeft      = 105
	keyRight     = 106
	keyDown      = 108
	btnLeft      = 272
	relX         = 0
	relY         = 1
)

var keyCharMap = map[uint16]rune{
	2: '1', 3: '2', 4: '3', 5: '4', 6: '5', 7: '6', 8: '7', 9: '8', 10: '9', 11: '0',
	12: '-', 13: '=', 16: 'q', 17: 'w', 18: 'e', 19: 'r', 20: 't', 21: 'y', 22: 'u',
	23: 'i', 24: 'o', 25: 'p', 30: 'a', 31: 's', 32: 'd', 33: 'f', 34: 'g', 35: 'h',
	36: 'j', 37: 'k', 38: 'l', 44: 'z', 45: 'x', 46: 'c', 47: 'v', 48: 'b', 49: 'n',
	50: 'm', 51: ',', 52: '.', 53: '/', 57: ' ',
}

// InputManager listens on all /dev/input/event* devices (keyboard + USB mouse + touchpad).
type InputManager struct {
	Events chan InputEvent
	mu     sync.Mutex
	curX   int
	curY   int
	maxW   int
	maxH   int
	files  []*os.File
	stop   chan struct{}
}

// StartInput opens available Linux evdev devices non-fatal (headless systems stay safe).
func StartInput(maxW, maxH int) *InputManager {
	im := &InputManager{
		Events: make(chan InputEvent, 64),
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
	close(im.stop)
	for _, f := range im.files {
		_ = f.Close()
	}
}

func (im *InputManager) emit(ev InputEvent) {
	select {
	case im.Events <- ev:
	default:
	}
}

func (im *InputManager) readLoop(f *os.File) {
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
		case evRel:
			im.mu.Lock()
			if code == relX {
				im.curX = max(0, min(im.maxW-1, im.curX+int(val)))
			} else if code == relY {
				im.curY = max(0, min(im.maxH-1, im.curY+int(val)))
			}
			cx, cy := im.curX, im.curY
			im.mu.Unlock()
			im.emit(InputEvent{Kind: "move", X: cx, Y: cy})
		case evKey:
			if val == 0 {
				continue // key release
			}
			if code == btnLeft && val == 1 {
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
			case keyEnter:
				im.emit(InputEvent{Kind: "key", Key: "enter"})
			case keyTab:
				im.emit(InputEvent{Kind: "key", Key: "tab"})
			case keyEsc:
				im.emit(InputEvent{Kind: "key", Key: "esc"})
			case keyBackspace:
				im.emit(InputEvent{Kind: "key", Key: "backspace"})
			default:
				if r, ok := keyCharMap[code]; ok {
					im.emit(InputEvent{Kind: "key", Key: string(r)})
				}
			}
		}
	}
}

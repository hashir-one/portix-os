package main

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	evSyn = 0x00
	evKey = 0x01
	evAbs = 0x03

	absX             = 0x00
	absY             = 0x01
	absMTPositionX   = 0x35
	absMTPositionY   = 0x36
	absMTTrackingID  = 0x39
	btnTouch         = 0x14a

	keyVolDown  = 114
	keyVolUp    = 115
	keyPower    = 116
	keyHome     = 102
	keyHomePage = 172
	keyMenu     = 139
	keyBack     = 158
)

type InputEventKind int

const (
	EventTap InputEventKind = iota + 1
	EventKeyPower
	EventKeyPowerLong
	EventKeyVolUp
	EventKeyVolDown
	EventKeyHome
	EventKeyHomeLong
	EventKeyBack
	EventKeyBackLong
)

type InputEvent struct {
	Kind InputEventKind
	X, Y int
}

type InputManager struct {
	Events chan InputEvent
	stop   chan struct{}
}

func StartInput() *InputManager {
	m := &InputManager{
		Events: make(chan InputEvent, 64),
		stop:   make(chan struct{}),
	}
	devs, _ := filepath.Glob("/dev/input/event*")
	for _, d := range devs {
		name := readEventName(d)
		low := strings.ToLower(name)
		switch {
		case strings.Contains(low, "touchscreen"):
			go m.readTouch(d)
		case strings.Contains(low, "power"), strings.Contains(low, "gpio_keys"), strings.Contains(low, "touchkey"):
			go m.readKeys(d)
		}
	}
	return m
}

func (m *InputManager) Close() {
	select {
	case <-m.stop:
	default:
		close(m.stop)
	}
}

func readEventName(devPath string) string {
	base := filepath.Base(devPath)
	b, err := os.ReadFile("/sys/class/input/" + base + "/device/name")
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func (m *InputManager) emit(ev InputEvent) {
	select {
	case m.Events <- ev:
	default:
	}
}

func (m *InputManager) readTouch(devPath string) {
	f, err := os.Open(devPath)
	if err != nil {
		return
	}
	defer f.Close()

	var buf [24]byte
	x, y := -1, -1
	down := false
	seenMT := false
	movedDown := false

	for {
		select {
		case <-m.stop:
			return
		default:
		}
		n, err := f.Read(buf[:])
		if err != nil || n < 24 {
			return
		}
		typ := binary.LittleEndian.Uint16(buf[16:18])
		code := binary.LittleEndian.Uint16(buf[18:20])
		val := int32(binary.LittleEndian.Uint32(buf[20:24]))

		switch typ {
		case evAbs:
			switch code {
			case absMTTrackingID:
				seenMT = true
				if val >= 0 {
					down = true
					movedDown = true
				} else if down {
					if x >= 0 && y >= 0 {
						m.emit(InputEvent{Kind: EventTap, X: x, Y: y})
					}
					down = false
				}
			case absMTPositionX:
				seenMT = true
				x = int(val)
			case absMTPositionY:
				seenMT = true
				y = int(val)
			case absX:
				if !seenMT {
					x = int(val)
				}
			case absY:
				if !seenMT {
					y = int(val)
				}
			}
		case evKey:
			if code == btnTouch {
				if val == 1 {
					down = true
					movedDown = true
				} else if val == 0 && down {
					if movedDown && x >= 0 && y >= 0 {
						m.emit(InputEvent{Kind: EventTap, X: x, Y: y})
					}
					down = false
					movedDown = false
				}
			}
		case evSyn:
			_ = movedDown
		}
	}
}

func (m *InputManager) readKeys(devPath string) {
	f, err := os.Open(devPath)
	if err != nil {
		return
	}
	defer f.Close()

	var buf [24]byte
	var pwrMu sync.Mutex
	var pwrTimer *time.Timer
	pwrLongFired := false
	var homeMu sync.Mutex
	var homeTimer *time.Timer
	homeLongFired := false
	var backMu sync.Mutex
	var backTimer *time.Timer
	backLongFired := false
	for {
		select {
		case <-m.stop:
			return
		default:
		}
		n, err := f.Read(buf[:])
		if err != nil || n < 24 {
			return
		}
		typ := binary.LittleEndian.Uint16(buf[16:18])
		code := binary.LittleEndian.Uint16(buf[18:20])
		val := int32(binary.LittleEndian.Uint32(buf[20:24]))
		if typ != evKey {
			continue
		}
		if code == keyPower {
			if val == 1 {
				pwrMu.Lock()
				pwrLongFired = false
				if pwrTimer != nil {
					pwrTimer.Stop()
				}
				pwrTimer = time.AfterFunc(1600*time.Millisecond, func() {
					pwrMu.Lock()
					pwrLongFired = true
					pwrMu.Unlock()
					m.emit(InputEvent{Kind: EventKeyPowerLong})
				})
				pwrMu.Unlock()
			} else if val == 0 {
				pwrMu.Lock()
				if pwrTimer != nil {
					pwrTimer.Stop()
					pwrTimer = nil
				}
				wasLong := pwrLongFired
				pwrLongFired = false
				pwrMu.Unlock()
				if !wasLong {
					m.emit(InputEvent{Kind: EventKeyPower})
				}
			}
			continue
		}
		if code == keyHome || code == keyHomePage {
			if val == 1 {
				homeMu.Lock()
				homeLongFired = false
				if homeTimer != nil {
					homeTimer.Stop()
				}
				homeTimer = time.AfterFunc(1600*time.Millisecond, func() {
					homeMu.Lock()
					homeLongFired = true
					homeMu.Unlock()
					m.emit(InputEvent{Kind: EventKeyHomeLong})
				})
				homeMu.Unlock()
			} else if val == 0 {
				homeMu.Lock()
				if homeTimer != nil {
					homeTimer.Stop()
					homeTimer = nil
				}
				wasLong := homeLongFired
				homeLongFired = false
				homeMu.Unlock()
				if !wasLong {
					m.emit(InputEvent{Kind: EventKeyHome})
				}
			}
			continue
		}
		if code == keyBack {
			if val == 1 {
				backMu.Lock()
				backLongFired = false
				if backTimer != nil {
					backTimer.Stop()
				}
				backTimer = time.AfterFunc(1200*time.Millisecond, func() {
					backMu.Lock()
					backLongFired = true
					backMu.Unlock()
					m.emit(InputEvent{Kind: EventKeyBackLong})
				})
				backMu.Unlock()
			} else if val == 0 {
				backMu.Lock()
				if backTimer != nil {
					backTimer.Stop()
					backTimer = nil
				}
				wasLong := backLongFired
				backLongFired = false
				backMu.Unlock()
				if !wasLong {
					m.emit(InputEvent{Kind: EventKeyBack})
				}
			}
			continue
		}
		if val != 1 {
			continue
		}
		switch code {
		case keyVolUp:
			m.emit(InputEvent{Kind: EventKeyVolUp})
		case keyVolDown:
			m.emit(InputEvent{Kind: EventKeyVolDown})
		}
	}
}

package vt

import (
	"bytes"
	"time"
	"unicode/utf8"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/ansi/parser"
)

const defaultSynchronizedOutputTimeout = 100 * time.Millisecond

var synchronizedOutputResetSequence = []byte(ansi.ResetModeSynchronizedOutput)

func (e *Emulator) beginSynchronizedOutput() {
	e.resetSynchronizedOutputState()
	e.syncOutputActive = true
	e.syncOutputDeadline = e.synchronizedOutputNow().Add(e.syncOutputTimeout)
}

func (e *Emulator) endSynchronizedOutput() {
	e.resetSynchronizedOutputState()
}

func (e *Emulator) flushExpiredSynchronizedOutput() {
	if !e.syncOutputActive || e.syncOutputDeadline.IsZero() {
		return
	}
	if e.synchronizedOutputNow().Before(e.syncOutputDeadline) {
		return
	}
	e.flushSynchronizedOutputBuffer(true)
}

func (e *Emulator) flushSynchronizedOutputBuffer(implicitReset bool) {
	buffered := append([]byte(nil), e.syncOutputBuffer...)
	e.resetSynchronizedOutputState()
	if len(buffered) > 0 {
		e.parseBytes(buffered)
	}
	if implicitReset {
		e.resetSynchronizedOutputMode()
	}
}

func (e *Emulator) resetSynchronizedOutputMode() {
	if !e.modes[ansi.ModeSynchronizedOutput].IsSet() {
		return
	}
	e.modes[ansi.ModeSynchronizedOutput] = ansi.ModeReset
	if e.cb.DisableMode != nil {
		e.cb.DisableMode(ansi.ModeSynchronizedOutput)
	}
}

func (e *Emulator) bufferSynchronizedOutput(p []byte) {
	if len(p) == 0 {
		return
	}
	e.syncOutputBuffer = append(e.syncOutputBuffer, p...)
	idx := bytes.Index(e.syncOutputBuffer, synchronizedOutputResetSequence)
	if idx < 0 {
		return
	}
	end := idx + len(synchronizedOutputResetSequence)
	buffered := append([]byte(nil), e.syncOutputBuffer[:end]...)
	suffix := append([]byte(nil), e.syncOutputBuffer[end:]...)
	e.resetSynchronizedOutputState()
	e.parseBytes(buffered)
	if len(suffix) == 0 {
		return
	}
	if e.syncOutputActive {
		e.bufferSynchronizedOutput(suffix)
		return
	}
	e.parseBytes(suffix)
}

func (e *Emulator) parseBytes(p []byte) {
	for i := 0; i < len(p); {
		// Runs of printable ASCII outside of any sequence are by far the most
		// common input, and are printed without going through the parser one
		// byte at a time. Neither fast path can start synchronized output, so
		// only bytes that go through the parser need the check below.
		if !e.reference && e.parser.State() == parser.GroundState {
			if b := p[i]; printableASCII(rune(b)) {
				j := i + 1
				for j < len(p) && printableASCII(rune(p[j])) {
					j++
				}
				e.printASCII(p[i:j])
				i = j
				continue
			} else if b >= 0xC2 && b <= 0xF4 {
				// So is a complete, valid UTF-8 character, which the parser
				// would collect a byte at a time and print the same way.
				// Partial and invalid ones are left to the parser.
				if r, n := utf8.DecodeRune(p[i:]); n > 1 {
					e.handlePrint(r)
					i += n
					continue
				}
			}
		}
		e.parser.Advance(p[i])
		i++
		if e.syncOutputActive {
			e.bufferSynchronizedOutput(p[i:])
			break
		}
	}
	// Flush the last cluster once the whole slice is written. Every sequence
	// handler flushes on its own way in, so a cluster only has to survive
	// until either the next printable character extends it or the write ends.
	if len(e.grapheme) > 0 {
		e.flushGrapheme()
	}
}

func (e *Emulator) resetSynchronizedOutputState() {
	e.syncOutputActive = false
	e.syncOutputBuffer = nil
	e.syncOutputDeadline = time.Time{}
}

func (e *Emulator) synchronizedOutputNow() time.Time {
	if e.now == nil {
		e.now = time.Now
	}
	return e.now()
}

package logger

import (
	"bytes"
	"io"
	"log"
	"strings"
	"sync"
)

const maxLines = 300

// RingBuffer хранит последние N строк логов в памяти для отображения в интерфейсе вместо консоли.
type RingBuffer struct {
	mu      sync.RWMutex
	lines   []string
	partial bytes.Buffer
}

var Global = &RingBuffer{
	lines: make([]string, 0, maxLines),
}

// Init подключает буфер к стандартному логгеру Go (и дублирует в переданный writer, если он не nil).
func Init(extra io.Writer) {
	log.SetFlags(log.Ldate | log.Ltime)
	if extra != nil {
		log.SetOutput(io.MultiWriter(extra, Global))
	} else {
		log.SetOutput(Global)
	}
}

func (rb *RingBuffer) Write(p []byte) (int, error) {
	rb.mu.Lock()
	defer rb.mu.Unlock()

	rb.partial.Write(p)
	for {
		line, err := rb.partial.ReadString('\n')
		if err != nil {
			// Неполная строка — возвращаем обратно в буфер
			rb.partial.WriteString(line)
			break
		}
		trimmed := strings.TrimRight(line, "\r\n")
		if trimmed != "" {
			if len(rb.lines) >= maxLines {
				rb.lines = append(rb.lines[1:], trimmed)
			} else {
				rb.lines = append(rb.lines, trimmed)
			}
		}
	}
	return len(p), nil
}

// Lines возвращает копию всех сохраненных строк лога.
func (rb *RingBuffer) Lines() []string {
	rb.mu.RLock()
	defer rb.mu.RUnlock()
	out := make([]string, len(rb.lines))
	copy(out, rb.lines)
	return out
}

// Clear очищает буфер логов.
func (rb *RingBuffer) Clear() {
	rb.mu.Lock()
	defer rb.mu.Unlock()
	rb.lines = rb.lines[:0]
}

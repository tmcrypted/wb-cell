package voice

import (
	"log"
	"os/exec"
	"strings"
	"sync"
	"syscall"
)

var (
	voiceMu sync.Mutex
)

// Speak произносит текст через системный синтезатор речи Windows (асинхронно, с ускорением в 1.5 раза)
func Speak(text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	log.Printf("[Voice] 📢 Голос: \"%s\"\n", text)
	go func(phrase string) {
		voiceMu.Lock()
		defer voiceMu.Unlock()

		safePhrase := strings.ReplaceAll(phrase, "'", "")
		safePhrase = strings.ReplaceAll(safePhrase, "\"", "")
		safePhrase = strings.ReplaceAll(safePhrase, "`", "")
		safePhrase = strings.ReplaceAll(safePhrase, "$", "")

		// Rate = 2 дает ровно 1.5x ускорение (диапазон SAPI от -10 до +10, где 0 - стандарт)
		psScript := "Add-Type -AssemblyName System.Speech; $synth = New-Object System.Speech.Synthesis.SpeechSynthesizer; $synth.Rate = 2; $synth.Speak('" + safePhrase + "')"
		cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-WindowStyle", "Hidden", "-Command", psScript)
		cmd.SysProcAttr = &syscall.SysProcAttr{
			HideWindow:    true,
			CreationFlags: 0x08000000, // CREATE_NO_WINDOW
		}
		_ = cmd.Run()
	}(text)
}

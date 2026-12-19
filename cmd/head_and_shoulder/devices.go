package main

import (
	"context"
	"fmt"
	"os"
	"time"

	"github.com/JakeNLelis/head_and_shoulder/internal/config"
	"github.com/JakeNLelis/head_and_shoulder/internal/voice"
)

func devicesCmd() {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	out, err := voice.ListDevices(ctx, "")
	if err != nil {
		fmt.Fprintln(os.Stderr, "head_and_shoulder devices:", err)
		os.Exit(1)
	}
	fmt.Println(out)
	p, _ := config.Path()
	fmt.Println()
	fmt.Println("To select a microphone, add under [voice] in " + p + ":")
	fmt.Println()
	fmt.Println("[voice]")
	fmt.Println(`device = "<device name from above>"`)
	fmt.Println(`stt_url = "http://127.0.0.1:8178/v1"`)
}

func buildVoice(cfg config.Config, readOnly bool) (voice.Recorder, voice.Transcriber, error) {
	if readOnly {
		return nil, nil, nil
	}
	var sttCfg voice.STTConfig
	if cfg.Voice.STTURL != nil {
		sttCfg.BaseURL = *cfg.Voice.STTURL
	}
	if cfg.Voice.Model != nil {
		sttCfg.Model = *cfg.Voice.Model
	}
	if cfg.Voice.Language != nil {
		sttCfg.Language = *cfg.Voice.Language
	}
	if cfg.Voice.AllowRemote != nil {
		sttCfg.AllowRemote = *cfg.Voice.AllowRemote
	}
	if cfg.Voice.APIKeyEnv != nil {
		sttCfg.APIKeyEnv = *cfg.Voice.APIKeyEnv
	}
	stt, err := voice.NewSTTClient(sttCfg)
	if err != nil {
		return nil, nil, err
	}
	device := ""
	if cfg.Voice.Device != nil {
		device = *cfg.Voice.Device
	}
	return voice.NewFFmpegRecorder(device), stt, nil
}

package server

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	maxConcurrentAudioTransfers = 8
	transcodeTimeout            = 12 * time.Hour
)

type transcodeOptions struct {
	format  string
	bitrate int
	offset  int64
}

func parseTranscodeOptions(query url.Values, name string) (*transcodeOptions, error) {
	format := strings.ToLower(query.Get("format"))
	if format == "raw" {
		return nil, nil
	}
	if format != "" && format != "mp3" && format != "opus" {
		return nil, errors.New("unsupported streaming format")
	}
	bitrate := 0
	if value := query.Get("maxBitRate"); value != "" {
		parsed, err := strconv.Atoi(value)
		if err != nil || parsed < 0 || (parsed > 0 && parsed < 8) {
			return nil, errors.New("invalid maxBitRate")
		}
		bitrate = parsed
	}
	offset := int64(0)
	if value := query.Get("timeOffset"); value != "" {
		parsed, err := strconv.ParseInt(value, 10, 64)
		if err != nil || parsed < 0 {
			return nil, errors.New("invalid timeOffset")
		}
		offset = parsed
	}
	if format == "" && bitrate == 0 && offset == 0 {
		return nil, nil
	}
	if format == "" {
		format = "mp3"
	}
	if bitrate == 0 && offset == 0 && strings.EqualFold(filepath.Ext(name), "."+format) {
		return nil, nil
	}
	if bitrate == 0 {
		bitrate = 128
		if format == "opus" {
			bitrate = 96
		}
	}
	if bitrate > 320 {
		bitrate = 320
	}
	if format == "mp3" {
		for _, supported := range []int{320, 256, 224, 192, 160, 128, 112, 96, 80, 64, 56, 48, 40, 32, 24, 16, 8} {
			if supported <= bitrate {
				bitrate = supported
				break
			}
		}
	}
	return &transcodeOptions{format: format, bitrate: bitrate, offset: offset}, nil
}

func (h *RESTHandler) transcode(w http.ResponseWriter, r *http.Request, file *os.File, options transcodeOptions) {
	ctx, cancel := context.WithTimeout(r.Context(), transcodeTimeout)
	defer cancel()
	args := []string{
		"-hide_banner", "-loglevel", "error", "-nostdin",
		"-protocol_whitelist", "file,pipe",
		"-format_whitelist", "mp3,ogg,aac,mov,flac,wav,asf,aiff,ape,mpc,shorten,matroska",
	}
	if options.offset > 0 {
		args = append(args, "-ss", strconv.FormatInt(options.offset, 10))
	}
	args = append(args, "-i", "/dev/stdin", "-map", "0:a:0", "-vn", "-b:a", strconv.Itoa(options.bitrate)+"k")
	if options.format == "opus" {
		args = append(args, "-c:a", "libopus", "-vbr", "off", "-f", "opus", "pipe:1")
	} else {
		args = append(args, "-c:a", "libmp3lame", "-f", "mp3", "pipe:1")
	}
	cmd := exec.CommandContext(ctx, "ffmpeg", args...)
	cmd.Stdin = file
	var stderr limitedBuffer
	cmd.Stderr = &stderr
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		h.internalError(w, "prepare audio transcoder", err)
		return
	}
	if err := cmd.Start(); err != nil {
		h.internalError(w, "start audio transcoder", err)
		return
	}
	output := bufio.NewReader(stdout)
	if _, err := output.Peek(1); err != nil {
		waitErr := cmd.Wait()
		h.logger.Printf("transcode audio: %v; %v; %s", err, waitErr, stderr.String())
		http.Error(w, "audio transcoding failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Accept-Ranges", "none")
	if options.format == "opus" {
		w.Header().Set("Content-Type", "audio/ogg")
	} else {
		w.Header().Set("Content-Type", "audio/mpeg")
	}
	if r.Method != http.MethodHead {
		if _, err := io.Copy(w, output); err != nil {
			cancel()
			h.logger.Printf("write transcoded audio: %v", err)
		}
	} else {
		cancel()
	}
	if err := cmd.Wait(); err != nil && r.Context().Err() == nil && r.Method != http.MethodHead {
		h.logger.Printf("transcode audio: %v; %s", err, stderr.String())
	}
}

type limitedBuffer struct {
	buffer bytes.Buffer
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	const limit = 4096
	n := len(p)
	if remaining := limit - b.buffer.Len(); remaining > 0 {
		if len(p) > remaining {
			p = p[:remaining]
		}
		if _, err := b.buffer.Write(p); err != nil {
			return 0, fmt.Errorf("buffer transcoder error output: %w", err)
		}
	}
	return n, nil
}

func (b *limitedBuffer) String() string {
	return b.buffer.String()
}

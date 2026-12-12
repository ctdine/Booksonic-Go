package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"syscall"
	"testing"
	"time"
)

func init() {
	if pidFile := os.Getenv("BOOKSONIC_TEST_TRANSCODER_PID"); pidFile != "" {
		if err := os.WriteFile(pidFile, []byte(strconv.Itoa(os.Getpid())), 0600); err != nil {
			os.Exit(1)
		}
		if _, err := os.Stdout.Write(bytes.Repeat([]byte("x"), 65536)); err != nil {
			os.Exit(1)
		}
		time.Sleep(time.Minute)
		os.Exit(0)
	}
}

type disconnectWriter struct {
	header http.Header
	cancel context.CancelFunc
}

func (w *disconnectWriter) Header() http.Header { return w.header }
func (*disconnectWriter) WriteHeader(int)       {}
func (w *disconnectWriter) Write([]byte) (int, error) {
	w.cancel()
	return 0, io.ErrClosedPipe
}

func TestTranscodeStopsWhenListenerDisconnects(t *testing.T) {
	dir := t.TempDir()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(executable, filepath.Join(dir, "ffmpeg")); err != nil {
		t.Fatal(err)
	}
	pidFile := filepath.Join(dir, "pid")
	t.Setenv("PATH", dir)
	t.Setenv("BOOKSONIC_TEST_TRANSCODER_PID", pidFile)
	file, err := os.CreateTemp(dir, "input")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	request := httptest.NewRequest(http.MethodGet, "/rest/stream", nil).WithContext(ctx)
	writer := &disconnectWriter{header: make(http.Header), cancel: cancel}
	handler := &RESTHandler{logger: log.New(io.Discard, "", 0), limits: DefaultStreamLimits()}
	done := make(chan struct{})
	go func() {
		handler.transcode(writer, request, file, transcodeOptions{format: "mp3", bitrate: 128})
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("transcoder did not stop after the listener disconnected")
	}
	pidText, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatal(err)
	}
	pid, err := strconv.Atoi(string(pidText))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(pid, 0); !errors.Is(err, syscall.ESRCH) {
		t.Fatalf("transcoder process %d still exists: %v", pid, err)
	}
}

func TestTranscodeOptions(t *testing.T) {
	tests := []struct {
		query string
		name  string
		want  *transcodeOptions
		bad   bool
	}{
		{"", "book.mp3", nil, false},
		{"format=raw&maxBitRate=64", "book.mp3", nil, false},
		{"format=mp3", "book.mp3", nil, false},
		{"format=mp3", "book.flac", &transcodeOptions{format: "mp3", bitrate: 128}, false},
		{"format=opus&maxBitRate=65", "book.mp3", &transcodeOptions{format: "opus", bitrate: 65}, false},
		{"maxBitRate=65", "book.mp3", &transcodeOptions{format: "mp3", bitrate: 64}, false},
		{"format=opus&timeOffset=10", "book.mp3", &transcodeOptions{format: "opus", bitrate: 96, offset: 10}, false},
		{"format=wav", "book.mp3", nil, true},
		{"maxBitRate=7", "book.mp3", nil, true},
		{"format=mp3&timeOffset=-1", "book.mp3", nil, true},
	}
	for _, test := range tests {
		t.Run(test.query+test.name, func(t *testing.T) {
			query, err := url.ParseQuery(test.query)
			if err != nil {
				t.Fatal(err)
			}
			got, err := parseTranscodeOptions(query, test.name)
			if (err != nil) != test.bad {
				t.Fatalf("options error = %v, want error %v", err, test.bad)
			}
			if (got == nil) != (test.want == nil) || (got != nil && *got != *test.want) {
				t.Fatalf("options = %+v, want %+v", got, test.want)
			}
		})
	}
}

type transcodeBarrierWriter struct {
	header  http.Header
	started chan struct{}
	release <-chan struct{}
	cancel  context.CancelFunc
}

func (w *transcodeBarrierWriter) Header() http.Header {
	return w.header
}

func (*transcodeBarrierWriter) WriteHeader(int) {}

func (w *transcodeBarrierWriter) Write([]byte) (int, error) {
	w.started <- struct{}{}
	<-w.release
	w.cancel()
	return 0, io.ErrClosedPipe
}

func TestConcurrentTranscodesLimitedPerUser(t *testing.T) {
	dir := t.TempDir()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(executable, filepath.Join(dir, "ffmpeg")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("BOOKSONIC_TEST_TRANSCODER_PID", filepath.Join(dir, "pid"))

	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "chapter.wav"), []byte("audio"), 0600); err != nil {
		t.Fatal(err)
	}
	handler, _ := newTestHandlerWithLibrary(t, root)
	indexes := request(handler, http.MethodGet, "/rest/getIndexes?u=listener&p=test-password&f=json")
	var envelope responseEnvelope
	if err := json.Unmarshal(indexes.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Response.Indexes == nil || len(envelope.Response.Indexes.Child) != 1 {
		t.Fatalf("missing test chapter: %s", indexes.Body.String())
	}
	target := fmt.Sprintf("/rest/stream?id=%d&u=listener&p=test-password&format=mp3&maxBitRate=64",
		envelope.Response.Indexes.Child[0].ID)

	release := make(chan struct{})
	var releaseOnce sync.Once
	releaseAll := func() { releaseOnce.Do(func() { close(release) }) }
	defer releaseAll()
	done := make(chan struct{}, 2)
	for range 2 {
		ctx, cancel := context.WithCancel(context.Background())
		writer := &transcodeBarrierWriter{
			header: make(http.Header), started: make(chan struct{}, 1), release: release, cancel: cancel,
		}
		go func(ctx context.Context, cancel context.CancelFunc, writer *transcodeBarrierWriter) {
			defer cancel()
			defer func() { done <- struct{}{} }()
			req := httptest.NewRequest(http.MethodGet, target, nil).WithContext(ctx)
			req.RemoteAddr = "192.0.2.10:12345"
			handler.ServeHTTP(writer, req)
		}(ctx, cancel, writer)
		select {
		case <-writer.started:
		case <-time.After(5 * time.Second):
			releaseAll()
			t.Fatal("an expected transcode did not reach its response writer")
		}
	}

	thirdContext, cancelThird := context.WithTimeout(context.Background(), 250*time.Millisecond)
	defer cancelThird()
	thirdRequest := httptest.NewRequest(http.MethodGet, target, nil).WithContext(thirdContext)
	thirdRequest.RemoteAddr = "192.0.2.10:12345"
	thirdResponse := httptest.NewRecorder()
	thirdDone := make(chan struct{})
	go func() {
		handler.ServeHTTP(thirdResponse, thirdRequest)
		close(thirdDone)
	}()
	select {
	case <-thirdDone:
	case <-time.After(5 * time.Second):
		releaseAll()
		t.Fatal("third transcode did not finish")
	}
	releaseAll()
	<-done
	<-done
	if thirdResponse.Code != http.StatusServiceUnavailable {
		t.Fatalf("third simultaneous transcode returned HTTP %d, want 503", thirdResponse.Code)
	}
}

func TestTranscodeProducesPlayableAudio(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not installed")
	}
	root := t.TempDir()
	chapter := filepath.Join(root, "chapter.wav")
	cmd := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration=3",
		"-c:a", "pcm_s16le", chapter)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generate input: %v: %s", err, output)
	}
	handler, _ := newTestHandlerWithLibrary(t, root)
	index := request(handler, http.MethodGet, "/rest/getIndexes?u=listener&p=test-password&f=json")
	var envelope responseEnvelope
	if err := json.Unmarshal(index.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Response.Indexes == nil || len(envelope.Response.Indexes.Child) != 1 {
		t.Fatalf("missing test chapter: %s", index.Body.String())
	}
	id := envelope.Response.Indexes.Child[0].ID
	for _, test := range []struct {
		format      string
		contentType string
		marker      []byte
	}{
		{"mp3", "audio/mpeg", []byte("ID3")},
		{"opus", "audio/ogg", []byte("OpusHead")},
	} {
		t.Run(test.format, func(t *testing.T) {
			target := fmt.Sprintf("/rest/stream?u=listener&p=test-password&id=%d&format=%s&maxBitRate=64&timeOffset=1", id, test.format)
			response := request(handler, http.MethodGet, target)
			if response.Code != http.StatusOK || response.Header().Get("Content-Type") != test.contentType {
				t.Fatalf("stream: HTTP %d, type %q: %s", response.Code, response.Header().Get("Content-Type"), response.Body.String())
			}
			if response.Header().Get("Accept-Ranges") != "none" || !bytes.Contains(response.Body.Bytes(), test.marker) {
				t.Fatalf("wrong transcoded output or range header")
			}
			if size := response.Body.Len(); size < 15000 || size > 20000 {
				t.Fatalf("64 kbps output for two seconds has unexpected size: %d bytes", size)
			}
			decode := exec.Command("ffmpeg", "-v", "error", "-i", "pipe:0", "-ac", "1", "-ar", "48000", "-f", "s16le", "pipe:1")
			decode.Stdin = bytes.NewReader(response.Body.Bytes())
			var stderr bytes.Buffer
			decode.Stderr = &stderr
			decoded, err := decode.Output()
			if err != nil {
				t.Fatalf("decode transcoded audio: %v: %s", err, stderr.String())
			}
			if samples := len(decoded) / 2; samples < 90000 || samples > 102000 {
				t.Fatalf("decoded %d samples, want approximately two seconds after seeking", samples)
			}
		})
	}
}

func TestDefaultTranscodeTimeoutIsEightHours(t *testing.T) {
	if transcodeTimeout != 8*time.Hour {
		t.Fatalf("transcode timeout = %s, want 8 hours", transcodeTimeout)
	}
}
func TestTranscodeFailureDoesNotReturnAudioSuccess(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not installed")
	}
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "bad.wav"), []byte("not audio"), 0600); err != nil {
		t.Fatal(err)
	}
	handler, _ := newTestHandlerWithLibrary(t, root)
	index := request(handler, http.MethodGet, "/rest/getIndexes?u=listener&p=test-password&f=json")
	var envelope responseEnvelope
	if err := json.Unmarshal(index.Body.Bytes(), &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Response.Indexes == nil || len(envelope.Response.Indexes.Child) != 1 {
		t.Fatalf("missing test chapter: %s", index.Body.String())
	}
	target := fmt.Sprintf("/rest/stream?u=listener&p=test-password&id=%d&format=mp3", envelope.Response.Indexes.Child[0].ID)
	response := request(handler, http.MethodGet, target)
	if response.Code != http.StatusInternalServerError {
		t.Fatalf("invalid audio returned HTTP %d, want 500", response.Code)
	}
}

func TestTranscodeSeekableM4BInput(t *testing.T) {
	if _, err := exec.LookPath("ffmpeg"); err != nil {
		t.Skip("ffmpeg is not installed")
	}
	path := filepath.Join(t.TempDir(), "chapter.m4b")
	cmd := exec.Command("ffmpeg", "-v", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration=2",
		"-c:a", "aac", "-f", "mp4", path)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generate input: %v: %s", err, output)
	}
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	handler := &RESTHandler{logger: log.New(io.Discard, "", 0), limits: DefaultStreamLimits()}
	response := httptest.NewRecorder()
	handler.transcode(response, httptest.NewRequest(http.MethodGet, "/rest/stream", nil), file,
		transcodeOptions{format: "mp3", bitrate: 64, offset: 1})
	if response.Code != http.StatusOK || !bytes.HasPrefix(response.Body.Bytes(), []byte("ID3")) {
		t.Fatalf("M4B transcode failed: HTTP %d, %s", response.Code, response.Body.String())
	}
}

func TestTranscodeUsesConfiguredTimeout(t *testing.T) {
	dir := t.TempDir()
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(executable, filepath.Join(dir, "ffmpeg")); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("BOOKSONIC_TEST_TRANSCODER_PID", filepath.Join(dir, "pid"))
	file, err := os.CreateTemp(dir, "input")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	requestContext, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	request := httptest.NewRequest(http.MethodGet, "/rest/stream", nil).WithContext(requestContext)
	handler := &RESTHandler{
		logger: log.New(io.Discard, "", 0),
		limits: StreamLimits{TranscodeTimeout: 30 * time.Millisecond},
	}
	started := time.Now()
	handler.transcode(httptest.NewRecorder(), request, file, transcodeOptions{format: "mp3", bitrate: 128})
	if elapsed := time.Since(started); elapsed >= 250*time.Millisecond {
		t.Fatalf("transcode ran for %s, configured timeout should stop it promptly", elapsed)
	}
}

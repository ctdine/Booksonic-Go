package server

import (
	"errors"
	"sync"
	"time"
)

type StreamLimits struct {
	MaxStreamsPerUser    int
	MaxStreamsTotal      int
	MaxTranscodesPerUser int
	MaxTranscodesTotal   int
	MaxHeaderBytes       int
	TranscodeTimeout     time.Duration
}

func DefaultStreamLimits() StreamLimits {
	return StreamLimits{
		MaxStreamsPerUser:    10,
		MaxStreamsTotal:      20,
		MaxTranscodesPerUser: 2,
		MaxTranscodesTotal:   4,
		MaxHeaderBytes:       16 * 1024,
		TranscodeTimeout:     transcodeTimeout,
	}
}

func (l StreamLimits) Validate() error {
	if l.MaxStreamsPerUser < 1 || l.MaxStreamsTotal < 1 ||
		l.MaxTranscodesPerUser < 1 || l.MaxTranscodesTotal < 1 {
		return errors.New("stream and transcode limits must be positive")
	}
	if l.MaxStreamsPerUser > l.MaxStreamsTotal ||
		l.MaxTranscodesPerUser > l.MaxTranscodesTotal ||
		l.MaxTranscodesPerUser > l.MaxStreamsPerUser ||
		l.MaxTranscodesTotal > l.MaxStreamsTotal {
		return errors.New("per-user or transcode limits cannot exceed their total limits")
	}
	if l.MaxHeaderBytes < 1024 || l.MaxHeaderBytes > 1024*1024 {
		return errors.New("maximum request header size must be between 1 KiB and 1 MiB")
	}
	if l.TranscodeTimeout <= 0 {
		return errors.New("transcode timeout must be positive")
	}
	return nil
}

type transferLimiter struct {
	mu               sync.Mutex
	limits           StreamLimits
	streamsByUser    map[string]int
	activeStreams    int
	transcodesByUser map[string]int
	activeTranscodes int
}

func newTransferLimiter(limits StreamLimits) *transferLimiter {
	return &transferLimiter{
		limits:           limits,
		streamsByUser:    make(map[string]int),
		transcodesByUser: make(map[string]int),
	}
}

func (l *transferLimiter) acquireStream(user string) func() {
	return l.acquire(user, l.streamsByUser, &l.activeStreams, l.limits.MaxStreamsPerUser, l.limits.MaxStreamsTotal)
}

func (l *transferLimiter) acquireTranscode(user string) func() {
	return l.acquire(user, l.transcodesByUser, &l.activeTranscodes, l.limits.MaxTranscodesPerUser, l.limits.MaxTranscodesTotal)
}

func (l *transferLimiter) acquire(user string, byUser map[string]int, total *int, perUserLimit, totalLimit int) func() {
	l.mu.Lock()
	if byUser[user] >= perUserLimit || *total >= totalLimit {
		l.mu.Unlock()
		return nil
	}
	byUser[user]++
	(*total)++
	l.mu.Unlock()

	var once sync.Once
	return func() {
		once.Do(func() {
			l.mu.Lock()
			byUser[user]--
			if byUser[user] == 0 {
				delete(byUser, user)
			}
			(*total)--
			l.mu.Unlock()
		})
	}
}

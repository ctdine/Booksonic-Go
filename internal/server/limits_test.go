package server

import "testing"

func TestTransferLimiterEnforcesPerUserAndGlobalLimits(t *testing.T) {
	limits := DefaultStreamLimits()
	limiter := newTransferLimiter(limits)
	var releases []func()
	for range limits.MaxStreamsPerUser {
		release := limiter.acquireStream("listener")
		if release == nil {
			t.Fatal("stream for listener was rejected below the per-user limit")
		}
		releases = append(releases, release)
	}
	if limiter.acquireStream("listener") != nil {
		t.Fatal("stream for listener was accepted above the per-user limit")
	}
	for range limits.MaxStreamsTotal - limits.MaxStreamsPerUser {
		release := limiter.acquireStream("another-listener")
		if release == nil {
			t.Fatal("stream was rejected below the total limit")
		}
		releases = append(releases, release)
	}
	if limiter.acquireStream("third-listener") != nil {
		t.Fatal("stream was accepted above the total limit")
	}
	releases[0]()
	release := limiter.acquireStream("third-listener")
	if release == nil {
		t.Fatal("stream remained blocked after an active stream ended")
	}
	release()
	for _, release := range releases[1:] {
		release()
	}
}

func TestTransferLimiterEnforcesTranscodeLimits(t *testing.T) {
	limits := DefaultStreamLimits()
	limiter := newTransferLimiter(limits)
	var streamReleases []func()
	var transcodeReleases []func()
	for range limits.MaxTranscodesPerUser {
		streamRelease := limiter.acquireStream("listener")
		transcodeRelease := limiter.acquireTranscode("listener")
		if streamRelease == nil || transcodeRelease == nil {
			t.Fatal("transcode was rejected below the per-user limit")
		}
		streamReleases = append(streamReleases, streamRelease)
		transcodeReleases = append(transcodeReleases, transcodeRelease)
	}
	if limiter.acquireTranscode("listener") != nil {
		t.Fatal("transcode was accepted above the per-user limit")
	}
	for range limits.MaxTranscodesTotal - limits.MaxTranscodesPerUser {
		streamRelease := limiter.acquireStream("another-listener")
		transcodeRelease := limiter.acquireTranscode("another-listener")
		if streamRelease == nil || transcodeRelease == nil {
			t.Fatal("transcode was rejected below the total limit")
		}
		streamReleases = append(streamReleases, streamRelease)
		transcodeReleases = append(transcodeReleases, transcodeRelease)
	}
	if limiter.acquireTranscode("third-listener") != nil {
		t.Fatal("transcode was accepted above the total limit")
	}
	for _, release := range transcodeReleases {
		release()
	}
	for _, release := range streamReleases {
		release()
	}
}

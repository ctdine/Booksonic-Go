.PHONY: apitest apitest-new

BOOKSONIC_URL ?= http://localhost:4041
export BOOKSONIC_URL

apitest:
	cd apitests && go test -count=1 -v ./...

apitest-new:
	@command -v ffmpeg >/dev/null || (echo "ffmpeg is required for transcoding tests" >&2; exit 1)
	go test -count=1 -run '^Test(Transcode|CoverArt|Stream|Download)' ./internal/server
	cd apitests && go test -count=1 -run '^(TestAuthentication|TestLibraryAndSearch|TestMedia|TestBookmark|TestUserIsolation)$$' ./...

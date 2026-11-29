.PHONY: apitest apitest-new

BOOKSONIC_URL ?= http://localhost:4041
export BOOKSONIC_URL

apitest:
	cd apitests && go test -count=1 -v ./...

apitest-new:
	cd apitests && go test -count=1 -run '^(TestAuthentication|TestLibraryAndSearch|TestBookmark)$$' ./...

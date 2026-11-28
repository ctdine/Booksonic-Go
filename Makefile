.PHONY: apitest

apitest:
	cd apitests && go test -count=1 -v ./...

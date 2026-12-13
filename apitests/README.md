# API tests

These tests talk to a running server over HTTP. They do not start a server or
read its database. They require [Go](https://go.dev/doc/install), `make`, and
the three fake books from `testdata/library` scanned into the server. Use a
dedicated test account with permission to scan and download.

In a terminal opened in the repository, set the server address and account
name. For example, for the local Go server:

```sh
export BOOKSONIC_URL=http://localhost:4041
export BOOKSONIC_USER=admin
```

Set `BOOKSONIC_PASSWORD` in the same terminal without displaying it:

```sh
printf 'Test account password: '
read -rs BOOKSONIC_PASSWORD
printf '\n'
export BOOKSONIC_PASSWORD
```

Then run `make apitest`. The missing-file test currently fails because the Go
server does not implement `getSong`. To run the supported API checks and
FFmpeg-dependent media tests, use `make apitest-new`.
The tests do not save the password in the repository. Use HTTPS for a server
outside your own machine: the plain-password compatibility test sends the
password to the server.

The suite creates and deletes a bookmark on the first fake chapter. It refuses
to overwrite an existing bookmark. It also starts a library scan. To test
separate users, set `BOOKSONIC_SECOND_USER` and
`BOOKSONIC_SECOND_PASSWORD` for a second dedicated account; otherwise that
test is explicitly skipped. Both accounts need access to the test library.

To record reference responses, use a server containing only fake data and run
`BOOKSONIC_RECORD_GOLDEN=1 make apitest` once. This writes or replaces files
in `apitests/golden`; normal test runs do not change them. Responses can
contain account names, book names, IDs, and dates, so review them before
committing. Do not record responses from a real library. Recording refuses
responses containing a test password, even if the match is another value
such as the account name.

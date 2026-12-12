# Feature coverage

These are black-box tests. The normal suite passed twice against the old
server, except that `TestUserIsolation` was skipped because a second test
account was not available. An API test does not prove an external
application's user interface or deployment.

| Scope feature | Test or gap |
| --- | --- |
| Ultrasonic login | `TestAuthentication` checks the Subsonic login styles; **not tested:** Ultrasonic itself. |
| At least two users with separate progress | `TestUserIsolation` when second-account environment variables are set; otherwise skipped. |
| Browse existing author/book folders | `TestLibraryAndSearch` and `fixture` use folder-based API methods. |
| Read a library from an SMB share | **Not tested:** no mounted SMB-backed test library is available. |
| Scan and search the library | `TestLibraryAndSearch`. |
| Play and resume | `TestMedia` tests streaming and seeking; `TestBookmark` tests saved positions. |
| Display cover art | `TestMedia` checks a downloadable, decodable image. |
| Download for offline listening | `make apitest-new` runs `TestMedia`, which checks downloaded chapter bytes match the raw stream, and Go tests for ranges and unsafe paths. Whole-folder downloads are not supported. |
| Administration web page for users and library folders | Go tests check administrator access, form protection, user management, and scanning. The library folder is configured through the environment; changing it in the page is not implemented. |
| Access through Cloudflare and Nginx Proxy Manager | **Not tested:** requires a configured external deployment. |
| Optionally find cover art online | **Not tested:** no online artwork provider or behavior is specified. |

module example.com/glassharbor-mudcast-bridge

go 1.26.9

require (
	example.com/mudcast-telnet-starter v0.0.0
	github.com/coder/websocket v1.8.17
	github.com/mudcast/mudcast/sdk/go v0.0.0
)

// Points at this checkout's SDK for offline, loopback-only testing. When
// copying this directory elsewhere, update the path to a local checkout's
// sdk/go module rather than downloading an unverified dependency.
replace github.com/mudcast/mudcast/sdk/go => ../../../../sdk/go

// tap.go is the tested Telnet tap pipeline from the bridge quickstart. The
// starter is stdlib-only, so this local path needs no go.sum lines; when
// copying the example out, point it at your copy of assets/telnet-starter.
replace example.com/mudcast-telnet-starter => ../telnet-starter

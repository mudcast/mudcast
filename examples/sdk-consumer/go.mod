module github.com/mudcast/mudcast/examples/sdk-consumer

go 1.26.9

require (
	github.com/coder/websocket v1.8.17
	github.com/mudcast/mudcast/sdk/go v0.0.0
)

replace github.com/mudcast/mudcast/sdk/go => ../../sdk/go

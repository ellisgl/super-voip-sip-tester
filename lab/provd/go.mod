// provd: the lab's provisioning server (TFTP, HTTP, HTTPS, FTP, DHCP). A separate module,
// so its dependencies never reach the app; it reads the app's model catalog.
module github.com/EllisGL/super-voip-sip-tester/lab/provd

go 1.27.5

require (
	github.com/EllisGL/super-voip-sip-tester v0.0.0
	github.com/insomniacslk/dhcp v0.0.0-20261014062924-c6bb46ad3f3a
	github.com/pin/tftp/v3 v3.2.0
	go.yaml.in/yaml/v3 v3.0.6
)

require (
	github.com/josharian/native v1.1.0 // indirect
	github.com/pierrec/lz4/v4 v4.1.14 // indirect
	github.com/u-root/uio v0.0.0-20230220225925-ffce2a382923 // indirect
	golang.org/x/net v0.63.0 // indirect
	golang.org/x/sys v0.50.0 // indirect
)

replace github.com/EllisGL/super-voip-sip-tester => ../..

// Package machine measures the memory a scan may use: the machine's, or less when a Linux control group (a container,
// a systemd unit) limits the process. Cores need no measure here: Go sets GOMAXPROCS from the CPU quota itself.
package machine

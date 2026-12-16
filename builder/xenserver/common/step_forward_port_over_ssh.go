package common

import (
	"context"
	"fmt"
	"log"

	"github.com/hashicorp/packer-plugin-sdk/multistep"
	"github.com/hashicorp/packer-plugin-sdk/packer"
)

type StepForwardPortOverSSH struct {
	RemotePort func(state multistep.StateBag) (int, error)
	RemoteDest func(state multistep.StateBag) (string, error)

	HostPortMin uint
	HostPortMax uint

	ResultKey string
}

func (s *StepForwardPortOverSSH) Run(ctx context.Context, state multistep.StateBag) multistep.StepAction {

	config := state.Get("commonconfig").(CommonConfig)
	ui := state.Get("ui").(packer.Ui)

	// Find a free local port:

	l, sshHostPort := FindPort(s.HostPortMin, s.HostPortMax)

	if l == nil || sshHostPort == 0 {
		ui.Error("Error: unable to find free host port. Try providing a larger range [host_port_min, host_port_max]")
		return multistep.ActionHalt
	}

	ui.Say(fmt.Sprintf("Creating a local port forward over SSH on local port %d", sshHostPort))

	hostAddress, _ := state.Get("ssh_address").(string)
	hostSshPort, _ := state.Get("ssh_port").(uint)
	remotePort, _ := s.RemotePort(state)
	remoteDest, _ := s.RemoteDest(state)
	remoteDestFunc := RemoteDestFunc(func() (string, error) { return s.RemoteDest(state) })

	go func() {
		// ssh_port_forward only returns when it fails.
		err := ssh_port_forward(l, remotePort, hostAddress, hostSshPort, config.Username, config.Password, remoteDestFunc)
		log.Printf("Port forward to %s:%d stopped: %s", remoteDest, remotePort, err)
	}()
	ui.Say(fmt.Sprintf("Port forward setup. %d ---> %s:%d on %s", sshHostPort, remoteDest, remotePort, hostAddress))

	// Provide the local port to future steps.
	state.Put(s.ResultKey, sshHostPort)

	return multistep.ActionContinue
}

func (s *StepForwardPortOverSSH) Cleanup(state multistep.StateBag) {}

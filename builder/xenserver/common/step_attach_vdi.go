package common

import (
	"context"
	"fmt"
	"log"

	"github.com/hashicorp/packer-plugin-sdk/multistep"
	"github.com/hashicorp/packer-plugin-sdk/packer"
	xsclient "github.com/terra-farm/go-xen-api-client"
)

type StepAttachVdi struct {
	VdiUuidKey string
	VdiType    xsclient.VbdType

	vdi xsclient.VDIRef
}

func (s *StepAttachVdi) Run(ctx context.Context, state multistep.StateBag) multistep.StepAction {
	ui := state.Get("ui").(packer.Ui)
	c := state.Get("client").(*Connection)

	log.Printf("Running attach vdi for key %s\n", s.VdiUuidKey)
	var vdiUuid string
	if vdiUuidRaw, ok := state.GetOk(s.VdiUuidKey); ok {
		vdiUuid = vdiUuidRaw.(string)
	} else {
		log.Printf("Skipping attach of '%s'", s.VdiUuidKey)
		return multistep.ActionContinue
	}

	var err error
	s.vdi, err = c.client.VDI.GetByUUID(c.session, vdiUuid)
	if err != nil {
		ui.Error(fmt.Sprintf("Unable to get VDI from UUID '%s': %s", vdiUuid, err.Error()))
		return multistep.ActionHalt
	}

	uuid := state.Get("instance_uuid").(string)
	instance, err := c.client.VM.GetByUUID(c.session, uuid)
	if err != nil {
		ui.Error(fmt.Sprintf("Unable to get VM from UUID '%s': %s", uuid, err.Error()))
		return multistep.ActionHalt
	}

	err = ConnectVdi(c, instance, s.vdi, s.VdiType)
	if err != nil {
		ui.Error(fmt.Sprintf("Error attaching VDI '%s': '%s'", vdiUuid, err.Error()))
		return multistep.ActionHalt
	}

	log.Printf("Attached VDI '%s'", vdiUuid)

	return multistep.ActionContinue
}

func (s *StepAttachVdi) Cleanup(state multistep.StateBag) {
	config := state.Get("commonconfig").(CommonConfig)
	c := state.Get("client").(*Connection)
	if config.ShouldKeepVM(state) {
		return
	}

	if s.vdi == "" {
		return
	}

	uuid := state.Get("instance_uuid").(string)
	vmRef, err := c.client.VM.GetByUUID(c.session, uuid)
	if err != nil {
		log.Printf("Unable to get VM from UUID '%s': %s", uuid, err.Error())
		return
	}

	vdiUuid := state.Get(s.VdiUuidKey).(string)

	err = DisconnectVdi(c, vmRef, s.vdi)
	if err != nil {
		log.Printf("Unable to disconnect VDI '%s': %s", vdiUuid, err.Error())
		return
	}
	log.Printf("Detached VDI '%s'", vdiUuid)
}

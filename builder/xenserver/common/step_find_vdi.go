package common

import (
	"context"
	"fmt"

	"github.com/hashicorp/packer-plugin-sdk/multistep"
	"github.com/hashicorp/packer-plugin-sdk/packer"
)

type StepFindVdi struct {
	VdiName       string
	ImagePathFunc func() string
	VdiUuidKey    string
}

func (s *StepFindVdi) Run(ctx context.Context, state multistep.StateBag) multistep.StepAction {
	ui := state.Get("ui").(packer.Ui)
	c := state.Get("client").(*Connection)

	// Ignore if VdiName is not specified
	if s.VdiName == "" {
		return multistep.ActionContinue
	}

	vdis, err := c.client.VDI.GetByNameLabel(c.session, s.VdiName)
	if err != nil {
		ui.Error(fmt.Sprintf("Unable to look up the VDI '%s': %s", s.VdiName, err.Error()))
		return multistep.ActionHalt
	}

	switch {
	case len(vdis) == 0:
		ui.Error(fmt.Sprintf("Couldn't find a VDI named '%s'", s.VdiName))
		return multistep.ActionHalt
	case len(vdis) > 1:
		ui.Error(fmt.Sprintf("Found more than one VDI with name '%s'. Name must be unique", s.VdiName))
		return multistep.ActionHalt
	}

	vdi := vdis[0]

	vdiUuid, err := c.client.VDI.GetUUID(c.session, vdi)
	if err != nil {
		ui.Error(fmt.Sprintf("Unable to get UUID of VDI '%s': %s", s.VdiName, err.Error()))
		return multistep.ActionHalt
	}
	state.Put(s.VdiUuidKey, vdiUuid)

	return multistep.ActionContinue
}

func (s *StepFindVdi) Cleanup(state multistep.StateBag) {}

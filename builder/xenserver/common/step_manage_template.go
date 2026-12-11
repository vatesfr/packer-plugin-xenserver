package common

import (
	"context"
	"fmt"

	"github.com/hashicorp/packer-plugin-sdk/multistep"
	"github.com/hashicorp/packer-plugin-sdk/packer"
	xsclient "github.com/terra-farm/go-xen-api-client"
)

// Looks up existing templates using the same name as the current build and stores them in the state bag.
//
// # Inputs (via multistep.StateBag):
//   - "ui": packer.Ui, used for user messages.
//   - "client": *Connection, the XenServer connection.
//   - "config": Config, contains the VMName to look up.
//
// Output:
//   - If templates are found, stores them in the StateBag under the key "existing_templates"
type StepGetVmTemplate struct {
	SkipStep bool
}

func (self *StepGetVmTemplate) Run(ctx context.Context, state multistep.StateBag) multistep.StepAction {
	if self.SkipStep {
		return multistep.ActionContinue
	}

	ui := state.Get("ui").(packer.Ui)
	c := state.Get("client").(*Connection)
	config := state.Get("config").(Config)
	vmRefs, err := c.client.VM.GetByNameLabel(c.session, config.VMName)
	if err != nil {
		ui.Error(fmt.Sprintf("Failed to get VMs with name '%s': %v", config.VMName, err.Error()))
		return multistep.ActionHalt
	}

	ui.Say("Step: Checking for pre-existing templates")

	var templates []xsclient.VMRef

	// Figure out which VMs with the same name as the current build are templates.
	for _, vm := range vmRefs {
		isTemplate, err := c.client.VM.GetIsATemplate(c.session, vm)

		if err != nil {
			ui.Error(fmt.Sprintf("Failed to check if existing VM '%s' is a template with error: %v", vm, err.Error()))
			return multistep.ActionHalt
		}

		if !isTemplate {
			continue
		}

		templates = append(templates, vm)
	}

	if len(templates) == 0 {
		ui.Message("Didn't find any existing templates. Proceeding with build.")
		return multistep.ActionContinue
	} else {
		ui.Message(fmt.Sprintf("Found %d existing templates with current build name: '%s'", len(templates), config.VMName))
		state.Put("existing_templates", templates)
	}
	return multistep.ActionContinue
}

func (self *StepGetVmTemplate) Cleanup(state multistep.StateBag) {}

// Removes old templates with the same name as the current build.
//
// # Inputs (via multistep.StateBag):
//   - "existing_templates": []xsclient.VMRef, set by StepGetVmTemplate.
//   - "ui": packer.Ui, used for user messages.
//   - "client": *Connection, used to interact with XenServer.
//
// # Behavior:
//   - If Force is true, deletes all existing templates.
//   - If Force is false or no templates exist, proceeds without deletion.
type StepCleanUpTemplate struct {
	Force bool
}

func (self *StepCleanUpTemplate) Run(ctx context.Context, state multistep.StateBag) multistep.StepAction {
	ui := state.Get("ui").(packer.Ui)
	c := state.Get("client").(*Connection)

	existing_templates := state.Get("existing_templates")

	ui.Say("Step: Cleaning up templates")

	if existing_templates != nil {
		templates := existing_templates.([]xsclient.VMRef)

		if self.Force {
			ui.Message(fmt.Sprintf("Deleting %d templates since -force was specified!", len(templates)))
			for _, template := range templates {
				// VM.destroy keeps the disks: collect them first so they don't end up orphaned.
				disks, err := GetDisks(c, template)
				if err != nil {
					ui.Error(fmt.Sprintf("Failed to get disks of template '%s': %v", template, err))
					return multistep.ActionHalt
				}
				if err := c.client.VM.Destroy(c.session, template); err != nil {
					ui.Error(fmt.Sprintf("Failed to destroy template '%s': %v", template, err))
					return multistep.ActionHalt
				}
				for _, vdi := range disks {
					// Keep a disk another VM still has a VBD on (fast clones have their own VDIs).
					vbds, err := c.client.VDI.GetVBDs(c.session, vdi)
					if err != nil {
						ui.Error(fmt.Sprintf("Failed to get VBDs of disk '%s' of template '%s', keeping it: %v", vdi, template, err))
						continue
					}
					if len(vbds) > 0 {
						ui.Message(fmt.Sprintf("Keeping disk '%s' of template '%s': still attached to another VM", vdi, template))
						continue
					}
					if err := c.client.VDI.Destroy(c.session, vdi); err != nil {
						ui.Error(fmt.Sprintf("Failed to destroy disk '%s' of template '%s': %v", vdi, template, err))
					}
				}
			}
		} else {
			ui.Message(fmt.Sprintf("Ignoring %d templates since -force was NOT specified!", len(templates)))
			return multistep.ActionContinue
		}
	} else {
		ui.Message("No existing templates to clean up.")
		return multistep.ActionContinue
	}
	return multistep.ActionContinue
}

func (self *StepCleanUpTemplate) Cleanup(state multistep.StateBag) {}

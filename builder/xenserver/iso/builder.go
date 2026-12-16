package iso

import (
	"context"
	"errors"
	"fmt"
	"path"
	"time"

	"github.com/hashicorp/hcl/v2/hcldec"
	"github.com/hashicorp/packer-plugin-sdk/communicator"
	"github.com/hashicorp/packer-plugin-sdk/multistep"
	commonsteps "github.com/hashicorp/packer-plugin-sdk/multistep/commonsteps"
	"github.com/hashicorp/packer-plugin-sdk/packer"
	hconfig "github.com/hashicorp/packer-plugin-sdk/template/config"
	"github.com/hashicorp/packer-plugin-sdk/template/interpolate"
	xsclient "github.com/terra-farm/go-xen-api-client"
	xscommon "github.com/xenserver/packer-builder-xenserver/builder/xenserver/common"
)

type Builder struct {
	config xscommon.Config
	runner multistep.Runner
}

func (b *Builder) ConfigSpec() hcldec.ObjectSpec { return b.config.FlatMapstructure().HCL2Spec() }

func (b *Builder) Prepare(raws ...interface{}) (params []string, warns []string, retErr error) {

	var errs *packer.MultiError

	err := hconfig.Decode(&b.config, &hconfig.DecodeOpts{
		Interpolate: true,
		InterpolateFilter: &interpolate.RenderFilter{
			Exclude: []string{
				"boot_command",
			},
		},
	}, raws...)

	if err != nil {
		errs = packer.MultiErrorAppend(errs, err)
	}

	errs = packer.MultiErrorAppend(
		errs, b.config.CommonConfig.Prepare(b.config.GetInterpContext(), &b.config.PackerConfig)...)
	errs = packer.MultiErrorAppend(errs, b.config.SSHConfig.Prepare(b.config.GetInterpContext())...)

	// Set default values

	if b.config.RawInstallTimeout == "" {
		b.config.RawInstallTimeout = "200m"
	}

	// Handle disk defaults: if no disks are configured, set up a single default disk
	if len(b.config.Disks) == 0 {
		diskName := "Packer-disk"
		if b.config.DiskName != "" {
			diskName = b.config.DiskName
		}
		diskSize := uint(40000)
		if b.config.DiskSize > 0 {
			diskSize = b.config.DiskSize
		}
		b.config.Disks = []xscommon.DiskConfig{
			{
				Name:   diskName,
				Size:   diskSize,
				SRName: b.config.SrName,
			},
		}
	} else {
		// Apply defaults to each disk that doesn't have a name or size
		for i := range b.config.Disks {
			if b.config.Disks[i].Name == "" {
				b.config.Disks[i].Name = fmt.Sprintf("Packer-disk-%d", i)
			}
			if b.config.Disks[i].Size == 0 {
				b.config.Disks[i].Size = 40000
			}
			// Use default SR if disk doesn't specify one
			if b.config.Disks[i].SRName == "" {
				b.config.Disks[i].SRName = b.config.SrName
			}
		}
	}

	if b.config.VCPUsMax == 0 {
		b.config.VCPUsMax = 1
	}

	if b.config.VCPUsAtStartup == 0 {
		b.config.VCPUsAtStartup = 1
	}

	if b.config.VCPUsAtStartup > b.config.VCPUsMax {
		b.config.VCPUsAtStartup = b.config.VCPUsMax
	}

	if b.config.VMMemory == 0 {
		b.config.VMMemory = 1024
	}

	if b.config.CloneTemplate == "" {
		b.config.CloneTemplate = "Other install media"
	}

	if b.config.Firmware == "" {
		b.config.Firmware = "bios"
	}

	// Template substitution

	templates := map[string]*string{
		"clone_template":  &b.config.CloneTemplate,
		"iso_checksum":    &b.config.ISOChecksum,
		"iso_url":         &b.config.ISOUrl,
		"iso_name":        &b.config.ISOName,
		"install_timeout": &b.config.RawInstallTimeout,
	}
	for i := range b.config.ISOUrls {
		templates[fmt.Sprintf("iso_urls[%d]", i)] = &b.config.ISOUrls[i]
	}

	// Validation

	b.config.InstallTimeout, err = time.ParseDuration(b.config.RawInstallTimeout)
	if err != nil {
		errs = packer.MultiErrorAppend(
			errs, fmt.Errorf("failed to parse install_timeout: %s", err))
	}

	if b.config.ISOName == "" {
		if len(b.config.ISOUrls) == 0 {
			if b.config.ISOUrl == "" {
				errs = packer.MultiErrorAppend(
					errs, errors.New("one of iso_url or iso_urls must be specified"))
			} else {
				b.config.ISOUrls = []string{b.config.ISOUrl}
			}

		} else if b.config.ISOUrl != "" {
			errs = packer.MultiErrorAppend(
				errs, errors.New("only one of iso_url or iso_urls may be specified"))
		}

		//The SDK can validate the ISO checksum and other sanity checks on the url.
		iso_config := commonsteps.ISOConfig{
			ISOChecksum: b.config.ISOChecksum,
			ISOUrls:     b.config.ISOUrls,
		}

		_, iso_errs := iso_config.Prepare(nil)
		for _, this_err := range iso_errs {
			errs = packer.MultiErrorAppend(errs, this_err)
		}
	}
	// Otherwise, an ISO name has been provided: it is attached from an available SR.

	if len(errs.Errors) > 0 {
		retErr = errors.New(errs.Error())
	}

	return nil, nil, retErr

}

func (b *Builder) Run(ctx context.Context, ui packer.Ui, hook packer.Hook) (packer.Artifact, error) {
	c, err := xscommon.NewXenAPIClient(b.config.HostIp, b.config.Username, b.config.Password)

	if err != nil {
		return nil, err
	}
	ui.Say("XAPI client session established")

	if _, err := c.GetClient().Host.GetAll(c.GetSessionRef()); err != nil {
		return nil, err
	}

	//Share state between the other steps using a statebag
	state := new(multistep.BasicStateBag)
	state.Put("client", c)
	state.Put("config", b.config)
	state.Put("commonconfig", b.config.CommonConfig)
	state.Put("hook", hook)
	state.Put("ui", ui)

	httpReqChan := make(chan string, 1)

	//Build the steps
	download_steps := []multistep.Step{
		&commonsteps.StepDownload{
			Checksum:    b.config.ISOChecksum,
			Description: "ISO",
			ResultKey:   "iso_path",
			Url:         b.config.ISOUrls,
		},
	}
	steps := []multistep.Step{
		&xscommon.StepPrepareOutputDir{
			Force: b.config.PackerForce,
			Path:  b.config.OutputDir,
		},
		&commonsteps.StepCreateCD{
			Files: b.config.CDFiles,
			Label: "cidata",
		},
		&commonsteps.StepCreateFloppy{
			Files: b.config.FloppyFiles,
			Label: "cidata",
		},
		&xscommon.StepHTTPServer{
			Chan: httpReqChan,
		},
		&xscommon.StepUploadVdi{
			VdiNameFunc: func() string {
				return "Packer-CD"
			},
			ImagePathFunc: func() string {
				if cdPath, ok := state.GetOk("cd_path"); ok {
					return cdPath.(string)
				}
				return ""
			},
			VdiUuidKey: "cd_vdi_uuid",
		},
		&xscommon.StepUploadVdi{
			VdiNameFunc: func() string {
				return "Packer-floppy-disk"
			},
			ImagePathFunc: func() string {
				if floppyPath, ok := state.GetOk("floppy_path"); ok {
					return floppyPath.(string)
				}
				return ""
			},
			VdiUuidKey: "floppy_vdi_uuid",
		},
		&xscommon.StepFindOrUploadVdi{
			StepUploadVdi: xscommon.StepUploadVdi{
				VdiNameFunc: func() string {
					if b.config.ISOName != "" {
						return b.config.ISOName
					}
					if len(b.config.ISOUrls) > 0 {
						return path.Base(b.config.ISOUrls[0])
					}
					return ""
				},
				ImagePathFunc: func() string {
					if isoPath, ok := state.GetOk("iso_path"); ok {
						return isoPath.(string)
					}
					return ""
				},
				VdiUuidKey:  "iso_vdi_uuid",
				PreserveVdi: b.config.ISOName != "",
			},
		},
		&xscommon.StepFindVdi{
			VdiName:    b.config.ToolsIsoName,
			VdiUuidKey: "tools_vdi_uuid",
		},
		&xscommon.StepFindVdi{
			VdiName:    b.config.ISOName,
			VdiUuidKey: "isoname_vdi_uuid",
		},
		&xscommon.StepGetVmTemplate{
			SkipStep: b.config.SkipSetTemplate,
		},
		&xscommon.StepCreateInstance{
			AssumePreInstalledOS: false,
		},
		&xscommon.StepAttachVdi{
			VdiUuidKey: "floppy_vdi_uuid",
			VdiType:    xsclient.VbdTypeFloppy,
		},
		&xscommon.StepAttachVdi{
			VdiUuidKey: "iso_vdi_uuid",
			VdiType:    xsclient.VbdTypeCD,
		},
		&xscommon.StepAttachVdi{
			VdiUuidKey: "tools_vdi_uuid",
			VdiType:    xsclient.VbdTypeCD,
		},
		&xscommon.StepAttachVdi{
			VdiUuidKey: "cd_vdi_uuid",
			VdiType:    xsclient.VbdTypeCD,
		},
		new(xscommon.StepStartVmPaused),
		new(xscommon.StepSetVmHostSshAddress),
		// &xscommon.StepForwardPortOverSSH{
		// 	RemotePort:  xscommon.InstanceVNCPort,
		// 	RemoteDest:  xscommon.InstanceVNCIP,
		// 	HostPortMin: self.config.HostPortMin,
		// 	HostPortMax: self.config.HostPortMax,
		// 	ResultKey:   "local_vnc_port",
		// },
		new(xscommon.StepBootWait),
		&xscommon.StepTypeBootCommand{
			Ctx: *b.config.GetInterpContext(),
		},
		&xscommon.StepWaitForIP{
			Chan:    httpReqChan,
			Timeout: b.config.InstallTimeout, // @todo change this
		},
		&xscommon.StepForwardPortOverSSH{
			RemotePort:  xscommon.InstanceSSHPort,
			RemoteDest:  xscommon.InstanceSSHIP,
			HostPortMin: b.config.HostPortMin,
			HostPortMax: b.config.HostPortMax,
			ResultKey:   "local_ssh_port",
		},
		&communicator.StepConnect{
			Config:    &b.config.SSHConfig.Comm,
			Host:      xscommon.InstanceSSHIP,
			SSHConfig: b.config.Comm.SSHConfigFunc(),
			SSHPort:   xscommon.InstanceSSHPort,
		},
		new(commonsteps.StepProvision),
		new(xscommon.StepShutdown),
	}

	if !b.config.SkipSetTemplate {
		steps = append(steps,
			&xscommon.StepCleanUpTemplate{
				Force: b.config.PackerForce,
			},
			new(xscommon.StepSetVmToTemplate))
	}

	steps = append(steps,
		&xscommon.StepDetachVdi{
			VdiUuidKey: "iso_vdi_uuid",
			Eject:      b.config.KeepCDDrive,
		},
		&xscommon.StepDetachVdi{
			VdiUuidKey: "isoname_vdi_uuid",
			Eject:      b.config.KeepCDDrive,
		},
		&xscommon.StepDetachVdi{
			VdiUuidKey: "tools_vdi_uuid",
		},
		&xscommon.StepDetachVdi{
			VdiUuidKey: "cd_vdi_uuid",
		},
		&xscommon.StepDetachVdi{
			VdiUuidKey: "floppy_vdi_uuid",
		},
		new(xscommon.StepExport))

	if b.config.ISOName == "" {
		steps = append(download_steps, steps...)
	}

	b.runner = &multistep.BasicRunner{Steps: steps}
	b.runner.Run(ctx, state)

	if rawErr, ok := state.GetOk("error"); ok {
		return nil, rawErr.(error)
	}

	// If we were interrupted or cancelled, then just exit.
	if _, ok := state.GetOk(multistep.StateCancelled); ok {
		return nil, errors.New("build was cancelled")
	}
	if _, ok := state.GetOk(multistep.StateHalted); ok {
		return nil, errors.New("build was halted")
	}

	artifact, _ := xscommon.NewArtifact(b.config.OutputDir)

	return artifact, nil
}

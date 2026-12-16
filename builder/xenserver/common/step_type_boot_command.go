package common

/* Heavily borrowed from builder/quemu/step_type_boot_command.go */

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"log"
	"net"
	"strings"
	"time"

	"github.com/hashicorp/packer-plugin-sdk/bootcommand"
	"github.com/hashicorp/packer-plugin-sdk/multistep"
	"github.com/hashicorp/packer-plugin-sdk/packer"
	"github.com/hashicorp/packer-plugin-sdk/template/interpolate"
	"github.com/mitchellh/go-vnc"
	xenapi "github.com/terra-farm/go-xen-api-client"
)

const KeyLeftShift uint32 = 0xFFE1

// readResponseHead reads an HTTP response up to the blank line that ends its
// headers, and no further: on the console connection, the VNC server's
// greeting follows, and vnc.Client must be the one to read it.
func readResponseHead(r io.Reader) ([]byte, error) {
	var head []byte
	b := make([]byte, 1)
	for !bytes.HasSuffix(head, []byte("\r\n\r\n")) {
		if _, err := io.ReadFull(r, b); err != nil {
			return head, err
		}
		head = append(head, b[0])
	}
	return head, nil
}

type bootCommandTemplateData struct {
	Name     string
	HTTPIP   string
	HTTPPort uint
}

type StepTypeBootCommand struct {
	Ctx interpolate.Context
}

func (step *StepTypeBootCommand) Run(ctx context.Context, state multistep.StateBag) multistep.StepAction {
	config := state.Get("config").(Config)
	ui := state.Get("ui").(packer.Ui)
	c := state.Get("client").(*Connection)
	httpPort := state.Get("http_port").(int)

	// skip this step if we have nothing to type
	if len(config.BootCommand) == 0 {
		return multistep.ActionContinue
	}

	// Prefer UUID lookup when available. Fall back to name lookup otherwise.
	var vmRef xenapi.VMRef
	rawUUID := state.Get("instance_uuid")
	instanceUUID, ok := rawUUID.(string)
	if ok && instanceUUID != "" {
		vmByID, err := c.client.VM.GetByUUID(c.session, instanceUUID)
		if err != nil {
			ui.Say("Failed to get VM by UUID. Falling back to name based lookup...")
		} else {
			vmRef = vmByID
		}
	}

	if vmRef == "" {
		vmByName, err := c.client.VM.GetByNameLabel(c.session, config.VMName)
		if err != nil {
			ui.Error(err.Error())
			state.Put("error", err)
			return multistep.ActionHalt
		}
		if len(vmByName) != 1 {
			ui.Error(fmt.Sprintf("expected to find a single VM, instead found '%d'. Ensure the VM name is unique", len(vmByName)))
			return multistep.ActionHalt
		}
		vmRef = vmByName[0]
	}

	consoles, err := c.client.VM.GetConsoles(c.session, vmRef)
	if err != nil {
		state.Put("error", err)
		ui.Error(err.Error())
		return multistep.ActionHalt
	}

	if len(consoles) != 1 {
		ui.Error(fmt.Sprintf("expected to find a VM console, instead found '%d'. Ensure there is only one console", len(consoles)))
		return multistep.ActionHalt
	}

	location, err := c.client.Console.GetLocation(c.session, consoles[0])
	if err != nil {
		ui.Error(err.Error())
		return multistep.ActionHalt
	}
	locationPieces := strings.SplitAfter(location, "/")
	consoleHost := strings.TrimSuffix(locationPieces[2], "/")
	ui.Say("Connecting to VNC over XAPI...")
	log.Printf("Connecting to host: %s", consoleHost)
	conn, err := net.Dial("tcp", fmt.Sprintf("%s:443", consoleHost))

	if err != nil {
		err := fmt.Errorf("Error connecting to VNC: %s", err)
		state.Put("error", err)
		ui.Error(err.Error())
		return multistep.ActionHalt
	}

	defer func() { _ = conn.Close() }()

	tlsConfig := &tls.Config{
		InsecureSkipVerify: true,
	}
	tlsConn := tls.Client(conn, tlsConfig)

	consoleLocation := strings.TrimSpace(fmt.Sprintf("/%s", locationPieces[len(locationPieces)-1]))
	httpReq := fmt.Sprintf("CONNECT %s HTTP/1.0\r\nHost: %s\r\nCookie: session_id=%s\r\n\r\n", consoleLocation, consoleHost, c.session)
	fmt.Printf("Sending the follow http req: %v", httpReq)

	ui.Say(fmt.Sprintf("Making HTTP request to initiate VNC connection: %s", httpReq))
	_, err = io.WriteString(tlsConn, httpReq)

	if err != nil {
		err := fmt.Errorf("failed to start vnc session: %v", err)
		state.Put("error", err)
		ui.Error(err.Error())
		return multistep.ActionHalt
	}

	response, err := readResponseHead(tlsConn)
	if err != nil {
		err := fmt.Errorf("failed to read vnc session response: %v", err)
		state.Put("error", err)
		ui.Error(err.Error())
		return multistep.ActionHalt
	}

	ui.Say(fmt.Sprintf("Received response: %s", string(response)))

	vncClient, err := vnc.Client(tlsConn, &vnc.ClientConfig{Exclusive: !config.PackerDebug})

	if err != nil {
		err := fmt.Errorf("Error establishing VNC session: %s", err)
		state.Put("error", err)
		ui.Error(err.Error())
		return multistep.ActionHalt
	}

	defer func() { _ = vncClient.Close() }()

	log.Printf("Connected to the VNC console: %s", vncClient.DesktopName)

	// find local ip
	envVar, err := ExecuteHostSSHCmd(state, "echo $SSH_CLIENT")
	if err != nil {
		ui.Error(fmt.Sprintf("Error detecting local IP: %s", err))
		return multistep.ActionHalt
	}
	if envVar == "" {
		ui.Error("Error detecting local IP: $SSH_CLIENT was empty")
		return multistep.ActionHalt
	}
	localIp := strings.Split(envVar, " ")[0]
	ui.Say(fmt.Sprintf("Found local IP: %s", localIp))

	step.Ctx.Data = &bootCommandTemplateData{
		config.VMName,
		localIp,
		uint(httpPort),
	}

	d := bootcommand.NewVNCDriver(vncClient, time.Second/10)

	ui.Say("Typing boot commands over VNC...")
	for _, command := range config.BootCommand {
		if len(command) == 0 {
			continue
		}
		command, err := interpolate.Render(command, &step.Ctx)
		if err != nil {
			err := fmt.Errorf("Error preparing boot command: %s", err)
			state.Put("error", err)
			ui.Error(err.Error())
			return multistep.ActionHalt
		}

		seq, err := bootcommand.GenerateExpressionSequence(command)
		if err != nil {
			err := fmt.Errorf("Error generating boot command: %s", err)
			state.Put("error", err)
			ui.Error(err.Error())
			return multistep.ActionHalt
		}

		if err := seq.Do(ctx, d); err != nil {
			err := fmt.Errorf("Error running boot command: %s", err)
			state.Put("error", err)
			ui.Error(err.Error())
			return multistep.ActionHalt
		}

	}

	return multistep.ActionContinue
}

func (step *StepTypeBootCommand) Cleanup(multistep.StateBag) {}

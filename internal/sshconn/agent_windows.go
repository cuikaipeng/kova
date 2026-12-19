//go:build windows

package sshconn

import (
	"io"
	"os"

	"golang.org/x/crypto/ssh/agent"
)

const windowsAgentPipe = `\\.\pipe\openssh-ssh-agent`

func dialAgent() (agent.ExtendedAgent, io.Closer, error) {
	f, err := os.OpenFile(windowsAgentPipe, os.O_RDWR, 0)
	if err != nil {
		return nil, nil, err
	}
	return agent.NewClient(f), f, nil
}

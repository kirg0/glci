//go:build docker

package app

import "github.com/kirg0/glci/internal/exec/docker"

var _ serviceSession = (*docker.Session)(nil)

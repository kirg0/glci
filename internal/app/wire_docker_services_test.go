//go:build docker

package app

import "github.com/kiril/glci/internal/exec/docker"

var _ serviceSession = (*docker.Session)(nil)

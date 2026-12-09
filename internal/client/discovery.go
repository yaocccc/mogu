package client

import (
	"errors"
	"github.com/yaocccc/mogu/internal/endpoint"
	"github.com/yaocccc/mogu/internal/proto"
	"os"
)

type Target struct {
	URL, Token string
	Local      bool
}

// Discover resolves flags, environment and finally local discovery. Never
// send a locally discovered token to a different explicit remote URL.
func Discover(address, token string) (Target, error) {
	if address == "" {
		address = os.Getenv(proto.EnvURL)
	}
	if token == "" {
		token = os.Getenv(proto.EnvToken)
	}
	if address != "" && token != "" {
		return Target{address, token, false}, nil
	}
	dir, err := endpoint.StateDir()
	if err != nil {
		return Target{}, err
	}
	e, err := endpoint.Read(dir)
	if address != "" {
		if err == nil && e.URL == address && e.Token != "" {
			return Target{address, e.Token, false}, nil
		}
		return Target{}, errors.New("explicit daemon URL requires --token or MOGU_TOKEN")
	}
	if err != nil {
		return Target{}, err
	}
	if token == "" {
		token = e.Token
	}
	return Target{e.URL, token, true}, nil
}

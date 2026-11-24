package main

import (
	"testing"

	"github.com/govengers/livewire/livewiretest"
	"github.com/stretchr/testify/require"

	"github.com/go-cryo/cryo/internal/controller"
)

func TestGeneratedClientsAreCurrent(t *testing.T) {
	t.Parallel()
	registry, err := controller.Contract()
	require.NoError(t, err)
	livewiretest.GeneratedIsCurrentStrict(t, registry, options("../.."))
}

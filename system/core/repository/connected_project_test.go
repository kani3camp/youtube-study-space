package repository

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestConnectedProjectIDRejectsMissingClient(t *testing.T) {
	_, err := ConnectedProjectID(nil)
	assert.Error(t, err)
}

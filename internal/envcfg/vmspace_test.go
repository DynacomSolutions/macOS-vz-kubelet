package envcfg

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestResolveVMSpace(t *testing.T) {
	c := ResolveVMSpace("", "")
	require.Equal(t, uint64(20_000_000_000), c.MinFree)
	require.Equal(t, uint64(40<<30), c.ReservePerVM)
	c = ResolveVMSpace(" 5000 ", "junk")
	require.Equal(t, uint64(5000), c.MinFree)
	require.Equal(t, uint64(40<<30), c.ReservePerVM)
	c = ResolveVMSpace("0", "123")
	require.Equal(t, uint64(0), c.MinFree, "0 turns the guard off")
	require.Equal(t, uint64(123), c.ReservePerVM)
}

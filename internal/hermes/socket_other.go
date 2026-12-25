//go:build !unix

package hermes

import "context"

// fromSocket leaves the named pipe of Windows to the hermes command.
func fromSocket(context.Context, string) (access, error) { return access{}, errUseCommand }

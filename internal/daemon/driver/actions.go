package driver

import "context"

// CommandSource lists the commands of this live session, including any
// directory-specific extensions. A model directory is not a command source.
type CommandSource interface {
	Commands(context.Context) ([]Command, error)
}

// CommandPreviewer lists commands for a project without opening or creating a session.
type CommandPreviewer interface {
	PreviewCommands(ctx context.Context, cwd string) ([]Command, error)
}

type Command struct {
	Name, Description, Source string
}

// Compactor holds the native operation through completion. Close written
// exactly once at the write boundary or on preflight failure, so interruption
// cannot overtake the command. Never drop unsupported instructions silently.
type Compactor interface {
	CompactWritten(ctx context.Context, instructions string, written chan<- struct{}) error
}

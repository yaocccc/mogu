package driver

import "context"

// LiveRenamer changes a name on this writer without reopening it. Verify
// ownership and check the caller's mutation fence before the one native
// write. A successful return requires confirmation from this same writer.
type LiveRenamer interface {
	RenameLive(ctx context.Context, name string, check func(context.Context) error) error
}

// CommandSource lists the commands of this live session, including any
// directory-specific extensions. A model directory is not a command source.
type CommandSource interface {
	Commands(context.Context) ([]Command, error)
}

type Command struct {
	Name, Description, Source string
}

// Dequeuer withdraws both native queues once. Success returns both non-nil
// lists in order, with the original text. An uncertain withdrawal returns
// ErrDeliveryUnknown and no text; never replay it.
type Dequeuer interface {
	Dequeue(context.Context) (QueueSnapshot, error)
}

// Compactor holds the native operation through completion. Close written
// exactly once at the write boundary or on preflight failure, so interruption
// cannot overtake the command. Never drop unsupported instructions silently.
type Compactor interface {
	CompactWritten(ctx context.Context, instructions string, written chan<- struct{}) error
}

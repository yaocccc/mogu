package client

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"sync"

	"github.com/coder/websocket"
	"github.com/yaocccc/mogu/internal/proto"
)

// Pipe is the peer end of an in-memory Client transport created by NewPipe.
// It exchanges JSON-encoded protocol frames over Go channels without sockets,
// HTTP upgrades, or Noise handshakes.
type Pipe struct {
	in     <-chan []byte
	out    chan<- []byte
	closed chan struct{}
	once   *sync.Once
}

// NewPipe returns a Client connected to an in-memory Pipe peer using address
// as the client's display URL.
func NewPipe(address string) (*Client, *Pipe) {
	c2s := make(chan []byte, 64)
	s2c := make(chan []byte, 64)
	closed := make(chan struct{})
	once := new(sync.Once)
	clientEnd := &pipeTransport{in: s2c, out: c2s, closed: closed, once: once}
	peerEnd := &Pipe{in: c2s, out: s2c, closed: closed, once: once}
	return newClient(clientEnd, address), peerEnd
}

// ReadFrame reads and decodes the next protocol frame sent by the Client.
func (p *Pipe) ReadFrame(ctx context.Context) (proto.Frame, error) {
	if err := ctx.Err(); err != nil {
		return proto.Frame{}, err
	}
	var data []byte
	select {
	case data = <-p.in:
	default:
		select {
		case data = <-p.in:
		case <-p.closed:
			return proto.Frame{}, net.ErrClosed
		case <-ctx.Done():
			return proto.Frame{}, ctx.Err()
		}
	}
	var f proto.Frame
	if err := json.Unmarshal(data, &f); err != nil {
		return proto.Frame{}, err
	}
	return f, nil
}

// WriteFrame encodes and sends a protocol frame to the Client.
func (p *Pipe) WriteFrame(ctx context.Context, f proto.Frame) error {
	data, err := json.Marshal(f)
	if err != nil {
		return err
	}
	return p.WriteRaw(ctx, data)
}

// WriteRaw sends a raw JSON frame payload to the Client.
func (p *Pipe) WriteRaw(ctx context.Context, data []byte) error {
	select {
	case <-p.closed:
		return net.ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	cp := bytes.Clone(data)
	select {
	case p.out <- cp:
		return nil
	case <-p.closed:
		return net.ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Close closes both ends of the pipe.
func (p *Pipe) Close() error {
	p.once.Do(func() { close(p.closed) })
	return nil
}

// Done is closed when either end closes the pipe.
func (p *Pipe) Done() <-chan struct{} { return p.closed }

type pipeTransport struct {
	in     <-chan []byte
	out    chan<- []byte
	closed chan struct{}
	once   *sync.Once
}

func (p *pipeTransport) Read(ctx context.Context) (websocket.MessageType, []byte, error) {
	if err := ctx.Err(); err != nil {
		return 0, nil, err
	}
	select {
	case data := <-p.in:
		return websocket.MessageText, data, nil
	default:
	}
	select {
	case data := <-p.in:
		return websocket.MessageText, data, nil
	case <-p.closed:
		return 0, nil, net.ErrClosed
	case <-ctx.Done():
		return 0, nil, ctx.Err()
	}
}

func (p *pipeTransport) Write(ctx context.Context, _ websocket.MessageType, data []byte) error {
	select {
	case <-p.closed:
		return net.ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	cp := bytes.Clone(data)
	select {
	case p.out <- cp:
		return nil
	case <-p.closed:
		return net.ErrClosed
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *pipeTransport) CloseNow() error {
	p.once.Do(func() { close(p.closed) })
	return nil
}

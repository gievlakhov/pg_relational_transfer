package tracer

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
)

type testStream struct {
	grpc.ServerTransportStream
	header metadata.MD
}

func (s *testStream) SetHeader(md metadata.MD) error {
	s.header = md

	return nil
}

func TestUnaryTraceID(t *testing.T) {
	stream := new(testStream)
	ctx := grpc.NewContextWithServerTransportStream(t.Context(), stream)

	handler := func(ctx context.Context, _ any) (any, error) {
		return TraceID(ctx), nil
	}

	id, err := UnaryServerInterceptor()(ctx, nil, &grpc.UnaryServerInfo{}, handler)
	require.NoError(t, err)
	require.NotEmpty(t, id)

	header := stream.header.Get("x-pg-trace-id")
	require.Len(t, header, 1)
	require.Equal(t, id, header[0])
}

package main

import (
	"context"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/tap"
)

// maxConcurrentStreams bounds in-flight RPCs per connection.
const maxConcurrentStreams = 100

// requireAuthHeader rejects non-public RPCs without an authorization header before the request body is read and decoded.
func requireAuthHeader(ctx context.Context, info *tap.Info) (context.Context, error) {
	if publicMethods[info.FullMethodName] || len(info.Header.Get("authorization")) > 0 {
		return ctx, nil
	}
	return ctx, status.Error(codes.Unauthenticated, "missing authorization header")
}

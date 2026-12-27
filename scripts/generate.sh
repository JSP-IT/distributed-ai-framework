#!/bin/sh
# Generates the Go code of the node protocol. Needs protoc 37, protoc-gen-go v1.36.12 and protoc-gen-go-grpc v1.6.2 on
# the PATH (see CONTRIBUTING.md). CI checks that the result is the same as what is in the repository.
set -eu
cd "$(dirname "$0")/.."
protoc -I api/proto --go_out=. --go_opt=module=github.com/JSP-IT/distributed-ai-framework \
  --go-grpc_out=. --go-grpc_opt=module=github.com/JSP-IT/distributed-ai-framework \
  api/proto/daf/node/v1/node.proto

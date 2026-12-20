// Package panelv1: her panel over gRPC (panel.proto): the same calls and the same JSON as her panel's HTTP. panel.pb.go
// is generated (below); panel_grpc.go, its service for grpc-go, is in a build with the tag grpc only.
//
//go:generate protoc -I . -I /usr/include --go_out=. --go_opt=paths=source_relative --go_opt=Mgoogle/protobuf/empty.proto=google.golang.org/protobuf/types/known/emptypb --go_opt=Mgoogle/protobuf/struct.proto=google.golang.org/protobuf/types/known/structpb panel.proto
package panelv1

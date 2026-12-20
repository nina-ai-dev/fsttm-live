//go:build grpc

// panel_grpc.go: the Panel service of panel.proto for grpc-go, its server's interface, its registration and its
// client. Written by hand in protoc-gen-go-grpc's form (that generator was not at hand, 2026-12-21): regenerate it
// with protoc-gen-go-grpc when it is, the names stay. Only in a build with the tag grpc.
package panelv1

import (
	"context"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/structpb"
)

const (
	Panel_Events_FullMethodName       = "/fsttm.panel.v1.Panel/Events"
	Panel_State_FullMethodName        = "/fsttm.panel.v1.Panel/State"
	Panel_Conversation_FullMethodName = "/fsttm.panel.v1.Panel/Conversation"
	Panel_Recent_FullMethodName       = "/fsttm.panel.v1.Panel/Recent"
	Panel_Do_FullMethodName           = "/fsttm.panel.v1.Panel/Do"
	Panel_Prefs_FullMethodName        = "/fsttm.panel.v1.Panel/Prefs"
	Panel_Screen_FullMethodName       = "/fsttm.panel.v1.Panel/Screen"
	Panel_Guest_FullMethodName        = "/fsttm.panel.v1.Panel/Guest"
)

// PanelServer: what serves the Panel service.
type PanelServer interface {
	Events(*emptypb.Empty, grpc.ServerStreamingServer[Event]) error
	State(context.Context, *emptypb.Empty) (*structpb.Value, error)
	Conversation(context.Context, *emptypb.Empty) (*structpb.Value, error)
	Recent(context.Context, *emptypb.Empty) (*structpb.Value, error)
	Do(context.Context, *Action) (*structpb.Value, error)
	Prefs(context.Context, *structpb.Value) (*structpb.Value, error)
	Screen(context.Context, *structpb.Value) (*structpb.Value, error)
	Guest(context.Context, *structpb.Value) (*structpb.Value, error)
}

// RegisterPanelServer: the Panel service on s, served by srv.
func RegisterPanelServer(s grpc.ServiceRegistrar, srv PanelServer) {
	s.RegisterService(&Panel_ServiceDesc, srv)
}

// unary: one unary method's handler, its request read as In.
func unary[In any](name string, call func(PanelServer, context.Context, *In) (*structpb.Value, error)) grpc.MethodDesc {
	return grpc.MethodDesc{
		MethodName: name,
		Handler: func(srv any, ctx context.Context, dec func(any) error, ic grpc.UnaryServerInterceptor) (any, error) {
			in := new(In)
			if err := dec(in); err != nil {
				return nil, err
			}
			if ic == nil {
				return call(srv.(PanelServer), ctx, in)
			}
			info := &grpc.UnaryServerInfo{Server: srv, FullMethod: "/fsttm.panel.v1.Panel/" + name}
			return ic(ctx, in, info, func(ctx context.Context, req any) (any, error) {
				return call(srv.(PanelServer), ctx, req.(*In))
			})
		},
	}
}

// Panel_ServiceDesc: the Panel service, as grpc.RegisterService takes it.
var Panel_ServiceDesc = grpc.ServiceDesc{
	ServiceName: "fsttm.panel.v1.Panel",
	HandlerType: (*PanelServer)(nil),
	Methods: []grpc.MethodDesc{
		unary("State", PanelServer.State),
		unary("Conversation", PanelServer.Conversation),
		unary("Recent", PanelServer.Recent),
		unary("Do", PanelServer.Do),
		unary("Prefs", PanelServer.Prefs),
		unary("Screen", PanelServer.Screen),
		unary("Guest", PanelServer.Guest),
	},
	Streams: []grpc.StreamDesc{{
		StreamName:    "Events",
		ServerStreams: true,
		Handler: func(srv any, stream grpc.ServerStream) error {
			in := new(emptypb.Empty)
			if err := stream.RecvMsg(in); err != nil {
				return err
			}
			return srv.(PanelServer).Events(in, &grpc.GenericServerStream[emptypb.Empty, Event]{ServerStream: stream})
		},
	}},
	Metadata: "panel.proto",
}

// PanelClient: a client of the Panel service.
type PanelClient struct{ cc grpc.ClientConnInterface }

func NewPanelClient(cc grpc.ClientConnInterface) *PanelClient { return &PanelClient{cc} }

func (c *PanelClient) unary(ctx context.Context, method string, in any, opts ...grpc.CallOption) (*structpb.Value, error) {
	out := new(structpb.Value)
	if err := c.cc.Invoke(ctx, method, in, out, opts...); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *PanelClient) State(ctx context.Context, opts ...grpc.CallOption) (*structpb.Value, error) {
	return c.unary(ctx, Panel_State_FullMethodName, &emptypb.Empty{}, opts...)
}
func (c *PanelClient) Conversation(ctx context.Context, opts ...grpc.CallOption) (*structpb.Value, error) {
	return c.unary(ctx, Panel_Conversation_FullMethodName, &emptypb.Empty{}, opts...)
}
func (c *PanelClient) Recent(ctx context.Context, opts ...grpc.CallOption) (*structpb.Value, error) {
	return c.unary(ctx, Panel_Recent_FullMethodName, &emptypb.Empty{}, opts...)
}
func (c *PanelClient) Do(ctx context.Context, in *Action, opts ...grpc.CallOption) (*structpb.Value, error) {
	return c.unary(ctx, Panel_Do_FullMethodName, in, opts...)
}
func (c *PanelClient) Prefs(ctx context.Context, in *structpb.Value, opts ...grpc.CallOption) (*structpb.Value, error) {
	return c.unary(ctx, Panel_Prefs_FullMethodName, in, opts...)
}
func (c *PanelClient) Screen(ctx context.Context, in *structpb.Value, opts ...grpc.CallOption) (*structpb.Value, error) {
	return c.unary(ctx, Panel_Screen_FullMethodName, in, opts...)
}
func (c *PanelClient) Guest(ctx context.Context, in *structpb.Value, opts ...grpc.CallOption) (*structpb.Value, error) {
	return c.unary(ctx, Panel_Guest_FullMethodName, in, opts...)
}

// Events: her panel's events, as they come, until ctx ends.
func (c *PanelClient) Events(ctx context.Context, opts ...grpc.CallOption) (grpc.ServerStreamingClient[Event], error) {
	st, err := c.cc.NewStream(ctx, &Panel_ServiceDesc.Streams[0], Panel_Events_FullMethodName, opts...)
	if err != nil {
		return nil, err
	}
	x := &grpc.GenericClientStream[emptypb.Empty, Event]{ClientStream: st}
	if err := x.ClientStream.SendMsg(&emptypb.Empty{}); err != nil {
		return nil, err
	}
	if err := x.ClientStream.CloseSend(); err != nil {
		return nil, err
	}
	return x, nil
}

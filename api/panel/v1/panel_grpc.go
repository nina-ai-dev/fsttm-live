//go:build grpc

// panel_grpc.go: the Panel service of panel.proto for grpc-go, its server's interface, its registration and its
// client. Written by hand in protoc-gen-go-grpc's form (that generator was not at hand, 2026-12-21): regenerate it
// with protoc-gen-go-grpc when it is, the names stay. Only in a build with the tag grpc.
package panelv1

import (
	"context"

	"google.golang.org/grpc"
	"google.golang.org/protobuf/types/known/emptypb"
)

const (
	Panel_Stream_FullMethodName          = "/fsttm.panel.v1.Panel/Stream"
	Panel_GetState_FullMethodName        = "/fsttm.panel.v1.Panel/GetState"
	Panel_GetConversation_FullMethodName = "/fsttm.panel.v1.Panel/GetConversation"
	Panel_GetRecent_FullMethodName       = "/fsttm.panel.v1.Panel/GetRecent"
	Panel_Do_FullMethodName              = "/fsttm.panel.v1.Panel/Do"
	Panel_SetPrefs_FullMethodName        = "/fsttm.panel.v1.Panel/SetPrefs"
	Panel_SetScreen_FullMethodName       = "/fsttm.panel.v1.Panel/SetScreen"
)

// PanelServer: what serves the Panel service.
type PanelServer interface {
	Stream(*emptypb.Empty, grpc.ServerStreamingServer[Event]) error
	GetState(context.Context, *emptypb.Empty) (*State, error)
	GetConversation(context.Context, *emptypb.Empty) (*Events, error)
	GetRecent(context.Context, *emptypb.Empty) (*Events, error)
	Do(context.Context, *Action) (*Status, error)
	SetPrefs(context.Context, *Prefs) (*Prefs, error)
	SetScreen(context.Context, *ScreenWrite) (*ScreenAnswer, error)
}

// RegisterPanelServer: the Panel service on s, served by srv.
func RegisterPanelServer(s grpc.ServiceRegistrar, srv PanelServer) {
	s.RegisterService(&Panel_ServiceDesc, srv)
}

// unary: one unary method's handler, its request read as In.
func unary[In, Out any](name string, call func(PanelServer, context.Context, *In) (*Out, error)) grpc.MethodDesc {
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
		unary("GetState", PanelServer.GetState),
		unary("GetConversation", PanelServer.GetConversation),
		unary("GetRecent", PanelServer.GetRecent),
		unary("Do", PanelServer.Do),
		unary("SetPrefs", PanelServer.SetPrefs),
		unary("SetScreen", PanelServer.SetScreen),
	},
	Streams: []grpc.StreamDesc{{
		StreamName:    "Stream",
		ServerStreams: true,
		Handler: func(srv any, stream grpc.ServerStream) error {
			in := new(emptypb.Empty)
			if err := stream.RecvMsg(in); err != nil {
				return err
			}
			return srv.(PanelServer).Stream(in, &grpc.GenericServerStream[emptypb.Empty, Event]{ServerStream: stream})
		},
	}},
	Metadata: "panel.proto",
}

// PanelClient: a client of the Panel service.
type PanelClient struct{ cc grpc.ClientConnInterface }

func NewPanelClient(cc grpc.ClientConnInterface) *PanelClient { return &PanelClient{cc} }

func invoke[Out any](c *PanelClient, ctx context.Context, method string, in any, opts ...grpc.CallOption) (*Out, error) {
	out := new(Out)
	if err := c.cc.Invoke(ctx, method, in, out, opts...); err != nil {
		return nil, err
	}
	return out, nil
}

func (c *PanelClient) GetState(ctx context.Context, opts ...grpc.CallOption) (*State, error) {
	return invoke[State](c, ctx, Panel_GetState_FullMethodName, &emptypb.Empty{}, opts...)
}
func (c *PanelClient) GetConversation(ctx context.Context, opts ...grpc.CallOption) (*Events, error) {
	return invoke[Events](c, ctx, Panel_GetConversation_FullMethodName, &emptypb.Empty{}, opts...)
}
func (c *PanelClient) GetRecent(ctx context.Context, opts ...grpc.CallOption) (*Events, error) {
	return invoke[Events](c, ctx, Panel_GetRecent_FullMethodName, &emptypb.Empty{}, opts...)
}
func (c *PanelClient) Do(ctx context.Context, in *Action, opts ...grpc.CallOption) (*Status, error) {
	return invoke[Status](c, ctx, Panel_Do_FullMethodName, in, opts...)
}
func (c *PanelClient) SetPrefs(ctx context.Context, in *Prefs, opts ...grpc.CallOption) (*Prefs, error) {
	return invoke[Prefs](c, ctx, Panel_SetPrefs_FullMethodName, in, opts...)
}
func (c *PanelClient) SetScreen(ctx context.Context, in *ScreenWrite, opts ...grpc.CallOption) (*ScreenAnswer, error) {
	return invoke[ScreenAnswer](c, ctx, Panel_SetScreen_FullMethodName, in, opts...)
}

// Stream: her panel's events, as they come, until ctx ends.
func (c *PanelClient) Stream(ctx context.Context, opts ...grpc.CallOption) (grpc.ServerStreamingClient[Event], error) {
	st, err := c.cc.NewStream(ctx, &Panel_ServiceDesc.Streams[0], Panel_Stream_FullMethodName, opts...)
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

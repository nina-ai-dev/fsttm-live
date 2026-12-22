// Package web registers her panel plugin ("web": her panel's HTTP, and its gRPC in a build with the tag grpc) for
// pkg/dialogue's StartPlugins. A program that wants her panel imports it:
//
//	import _ "github.com/nina-ai-dev/fsttm-live/pkg/plugins/web"
//
// pkg/dialogue registers no plugin itself: a program embedding the dialogue carries only the plugins it imports (a
// car's core, gRPC only, no buttons, carries neither web's pages nor gpio's lines unless it says so).
package web

import _ "github.com/nina-ai-dev/fsttm-live/internal/plugins/web"

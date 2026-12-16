package audio

import "golang.org/x/sys/unix"

// smallPipe: the player's pipe made small (4 KB), so what is written is played within ~85 ms and a duck is heard at
// once. Linux's (Android's too) F_SETPIPE_SZ.
func smallPipe(fd uintptr) { unix.FcntlInt(fd, unix.F_SETPIPE_SZ, 4096) }

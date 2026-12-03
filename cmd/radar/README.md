# radar

An HLK-LD2410C mmWave radar on a Raspberry Pi's UART: who is in front of Nina's screen. It lifts the screen's lock when
someone comes (the kiosk's `idle-wake.sh`), and can post presence to Nina's panel (`-nina`) or to Home Assistant
(`-hass`). Mounted behind a screen, its own clutter is taken out by signal strength (`-still-min`, `-near-cm`): see
`someone.go` and its test, made from pero's recordings.

Released on its own (tags `radar-v*`, `.github/workflows/radar.yml`): linux amd64 and arm64, and `radar-install.sh`:

```sh
curl -fsSL https://github.com/nina-ai-dev/fsttm-live/releases/latest/download/radar-install.sh | bash
```

How a Nina Pi is put together (Nina in Docker, the kiosk, the radar): nina-ha-integration `live/PI.md`.

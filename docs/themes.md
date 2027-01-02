# Themes And Terminal Fonts

amux theme settings control human-facing status glyphs and status-line shape.
They do not change pane state, structured capture JSON, or event payloads.
Agents should keep using semantic fields such as pane state, tracked PRs,
and tracked issues instead of parsing rendered glyphs.

Config file: `~/.config/amux/config.toml` unless `AMUX_CONFIG` points
somewhere else.

## Icon Mode

`[theme] icons` selects the renderer icon preset:

```toml
[theme]
icons = "unicode" # ascii | unicode | nerd
```

Valid values:

| Value | Use when | Notes |
| --- | --- | --- |
| `unicode` | Your terminal handles common Unicode symbols. | Default. Uses compact symbols such as `●`, `◇`, `⚡`, and `[copy]`. |
| `ascii` | You need the safest fallback for plain terminals, CI logs, serial consoles, or remote environments with unknown font support. | Uses printable single-cell ASCII markers such as `*`, `.`, `+`, `#`, `I`, and `T`. |
| `nerd` | Your terminal is configured to use a Nerd Font-compatible patched font. | Uses Private Use Area glyphs for the program in each pane, PRs, issues, tasks, copy mode, and connection state. |

Examples:

```toml
[theme]
icons = "ascii"
```

```toml
[theme]
icons = "unicode"
```

```toml
[theme]
icons = "nerd"
```

amux does not install, select, or manage terminal fonts. `icons = "nerd"` only
tells amux to emit Nerd Font glyphs. The terminal emulator still decides which
font is used to draw those glyphs.

Nerd Font icons and Powerline separators use Unicode Private Use Area code
points. Without a compatible patched font, those glyphs may render as boxes,
question marks, blank cells, or mismatched-width characters. That is a terminal
font setup problem, not a pane, PTY, or capture bug.

## Program Icons

With `icons = "nerd"`, the icon at the start of a pane's status line says what
runs in the pane:

| Program | Glyph | Code point |
| --- | --- | --- |
| Claude Code | `nf-md-asterisk` | U+F06C4 |
| Codex | `nf-md-atom` | U+F0768 |
| Antigravity | `nf-md-rocket` | U+F0463 |
| A shell or any other program | `nf-md-console_line` | U+F07B7 |

The icon is the same whether the pane is active, idle or the lead. The active
pane still stands out by its color, and a lead pane by its `[lead]` label. The
[busy spinner](#busy-icon) takes the icon's place while the pane is working.

The icon usually changes a few seconds after an agent starts or exits.
`amux list` shows the same agent.

The `unicode` and `ascii` presets have no program icons. Their icon shows the
pane's state: active, busy, idle or lead.

## Busy Icon

`[theme] busy_icon` says what a busy pane's status icon does. A pane is busy
until it has printed nothing for 2 seconds.

A pane that only answers your own clicks, pointer moves, scrolling or typing
keeps its normal icon and colors. If it still prints something a second or more
after your last input, the spinner starts. Input never stops a spinner that is
already running. This is up to each attached client, so another client on the
same session may still show the spinner. `amux list`, `amux wait` and events
count such a pane as busy.

```toml
[theme]
busy_icon = "spinner" # spinner | static
```

Valid values:

| Value | Use when | Notes |
| --- | --- | --- |
| `spinner` | You want to see at a glance which panes are working. | Default. Animates the icon in green, 8 frames a second: `⣾⣽⣻⢿⡿⣟⣯⣷`, or `\|/-\` with `icons = "ascii"`. With `status_style = "powerline"` it is dark on a green block. |
| `static` | You prefer no motion, or a slow link to the terminal. | Shows `○`, `●` or `▶` (or their icon-set equivalents) while busy. With `icons = "nerd"` that is the program icon, so a busy pane looks like an idle one. |

The spinner pauses, showing the static icon, while a chooser, a rename prompt,
pane labels or a pane-drag target is drawn over the panes. `amux capture`, in
every form, always shows the static icons.

## Status Style

`[theme] status_style` selects the status-line preset:

```toml
[theme]
status_style = "compact" # compact | plain | powerline
```

Valid values:

| Value | Use when | Notes |
| --- | --- | --- |
| `compact` | You want the default status-line layout. | Default. Uses normal separators and works with `ascii`, `unicode`, or `nerd` icons. |
| `plain` | You want to avoid Powerline separators. | A non-Powerline fallback style for terminals where separator glyphs are unreliable. |
| `powerline` | Your terminal font renders Powerline separator glyphs correctly. | Uses Powerline separators in pane status lines and the global bar. |

Icon mode and status style are independent:

```toml
[theme]
icons = "nerd"
status_style = "powerline"
```

If pane status separators render as boxes or look misaligned, keep the icon mode
you want and switch the status style back to a non-Powerline value:

```toml
[theme]
icons = "nerd"
status_style = "compact"
```

## Font Diagnostic

Run the local diagnostic to see what your current terminal font renders:

```bash
amux doctor fonts
```

The command prints samples for the `ascii`, `unicode`, and `nerd` icon presets,
plus the Powerline separators used by `status_style = "powerline"`. It does not
connect to an amux server, install fonts, change config, or mutate terminal
settings.

If any sample appears as a box, question mark, missing glyph, blank cell, or
badly aligned glyph, choose a fallback config until the terminal font is fixed:

```toml
[theme]
icons = "ascii"
status_style = "compact"
```

## Text Captures

Text-mode captures are useful for checking the shape of rendered status lines.
The exact colors are omitted here.

Default Unicode icons with compact status:

```text
● [pane-1] #42, LAB-1651 @gpu build



 amux │ SESSION          1 panes │ ? help │ 00:00
```

Nerd icons with compact status:

```text
󰞷 [pane-1] 42, LAB-1651 gpu  build



 amux │ SESSION          1 panes │ ? help │ 00:00
```

Nerd icons with Powerline status:

```text
󰞷 pane-142, LAB-1651gpu build



 amux  SESSION          1 panes  ? help  00:00
```

If the Nerd or Powerline examples look wrong in your editor or terminal, use the
diagnostic command in the terminal where you run amux. Markdown renderers,
browsers, and code review tools often use different fonts from your terminal.

## Fallback Guidance

Use `icons = "ascii"` and `status_style = "compact"` for CI, logs, remote shells
viewed through unknown terminal stacks, SSH sessions from minimal clients, and
any setup where glyph width matters more than visual density.

Use `icons = "unicode"` with `status_style = "compact"` as the default local
interactive setup. It keeps the existing compact status rendering without
depending on patched font glyphs.

Use `icons = "nerd"` only after confirming that the terminal profile used for
amux is configured with a Nerd Font-compatible patched font. Add
`status_style = "powerline"` only after Powerline separators also render
correctly.

Color and style-string customization is tracked separately in
[LAB-114](https://linear.app/weill-labs/issue/LAB-114/configurable-color-themes-and-style-strings).

# The live demo script of the prototype (`!`, esc, `D`, `v`, esc) played on the REAL shop
# stack of testdata/shop (`sh testdata/shop/setup.sh` first: api unhealthy behind a starting queue, web ready to rebuild).
# Same terminal settings as the demo, so the two GIFs can be stacked frame by frame.
# Run from a checkout after `make build` (bin/build/docker-compose): cd internal/tui/tapes && vhs demo-compare.tape
Output ours.gif
Set Shell bash
Set FontFamily "JetBrains Mono"
Set FontSize 13
Set LineHeight 1.0
Set Width 1720
Set Height 820
Set Padding 18
Set WindowBar Colorful
Set BorderRadius 10
Set Framerate 12
Set PlaybackSpeed 1.0
Set TypingSpeed 60ms
Set Theme { "name": "cockpit-dark", "black": "#0D1117", "red": "#FF7B72", "green": "#56D364", "yellow": "#E3B341", "blue": "#4C8DFF", "magenta": "#D2A8FF", "cyan": "#56D4DD", "white": "#E6EDF3", "brightBlack": "#6E7681", "brightRed": "#FFA198", "brightGreen": "#7EE787", "brightYellow": "#F2CC60", "brightBlue": "#79C0FF", "brightMagenta": "#E2C5FF", "brightCyan": "#87E8F0", "brightWhite": "#FFFFFF", "background": "#0D1117", "foreground": "#E6EDF3", "selection": "#264F78", "cursor": "#E6EDF3" }
Env COLORTERM "truecolor"
Hide
Type "top=$(cd ../../.. && pwd) && export PATH=$top/bin/build:$top/bin:$PATH && cd $top/internal/tui/testdata/shop && date +%s > web/stamp && clear && docker-compose tui"
Enter
Sleep 800ms
Show
Sleep 2s
Enter
Sleep 2s
Type "b"
Sleep 800ms
Type "7"
Sleep 800ms
Screenshot ours-build-dialog.png
Sleep 600ms
Enter
Sleep 3s
Screenshot ours-main.png
Sleep 600ms
Type "!"
Sleep 3500ms
Screenshot ours-diagnosis.png
Sleep 600ms
Escape
Sleep 1500ms
Type "]"
Sleep 1500ms
Screenshot ours-tab.png
Sleep 600ms
Type "D"
Sleep 2s
Type "v"
Sleep 3s
Screenshot ours-down.png
Sleep 600ms
Escape
Sleep 2s
Hide
Type "q"

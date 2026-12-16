# Two things the human asked for, on the real shop stack (`sh ../testdata/shop/setup.sh` first):
# the Inspect tab of a service that is not in trouble, and the up dialog (opens on the plain command).
# From a checkout after `make build`:  cd internal/tui/tapes && vhs inspect-up.tape
Output inspect-up.gif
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
Set TypingSpeed 45ms
Set Theme { "name": "cockpit-dark", "black": "#0D1117", "red": "#FF7B72", "green": "#56D364", "yellow": "#E3B341", "blue": "#4C8DFF", "magenta": "#D2A8FF", "cyan": "#56D4DD", "white": "#E6EDF3", "brightBlack": "#6E7681", "brightRed": "#FFA198", "brightGreen": "#7EE787", "brightYellow": "#F2CC60", "brightBlue": "#79C0FF", "brightMagenta": "#E2C5FF", "brightCyan": "#87E8F0", "brightWhite": "#FFFFFF", "background": "#0D1117", "foreground": "#E6EDF3", "selection": "#264F78", "cursor": "#E6EDF3" }
Env COLORTERM "truecolor"
Hide
Type "top=$(cd ../../.. && pwd) && export PATH=$top/bin/build:$top/bin:$PATH && cd $top/internal/tui/testdata/shop && clear && docker-compose tui"
Enter
Sleep 800ms
Show
Sleep 2s
Enter
Sleep 4s

# 1. the details of a healthy service (db), tab Inspect
Enter
Sleep 800ms
Type "]]]]]"
Sleep 2s
Screenshot ip-1-inspect.png
Type "["
Sleep 1500ms
Screenshot ip-2-health.png
Escape
Sleep 600ms

# 2. U opens the dialog on the plain command; mark two services, build, pull, recreate
Type "U"
Sleep 1s
Screenshot ip-3-up-plain.png
Space
Down
Space
Type "b"
Type "p"
Type "r"
Sleep 800ms
Screenshot ip-4-up-options.png
Escape
Sleep 500ms
Hide
Type "q"

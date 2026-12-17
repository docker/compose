# The header with the Compose version next to the context and the engine's version (real engine).
# From a checkout after `make build`:  cd internal/tui/tapes && vhs header.tape
Output header.gif
Set Shell bash
Set FontFamily "JetBrains Mono"
Set FontSize 13
Set Width 1720
Set Height 600
Set Padding 18
Set WindowBar Colorful
Set Theme { "name": "cockpit-dark", "black": "#0D1117", "red": "#FF7B72", "green": "#56D364", "yellow": "#E3B341", "blue": "#4C8DFF", "magenta": "#D2A8FF", "cyan": "#56D4DD", "white": "#E6EDF3", "brightBlack": "#6E7681", "brightRed": "#FFA198", "brightGreen": "#7EE787", "brightYellow": "#F2CC60", "brightBlue": "#79C0FF", "brightMagenta": "#E2C5FF", "brightCyan": "#87E8F0", "brightWhite": "#FFFFFF", "background": "#0D1117", "foreground": "#E6EDF3", "selection": "#264F78", "cursor": "#E6EDF3" }
Env COLORTERM "truecolor"
Hide
Type "top=$(cd ../../.. && pwd) && export PATH=$top/bin/build:$top/bin:$PATH && cd $top/internal/tui/testdata/shop && clear && docker-compose tui"
Enter
Sleep 800ms
Show
Sleep 2500ms
Screenshot hdr-1-projects.png
Enter
Sleep 3s
Screenshot hdr-2-cockpit.png
Type "?"
Sleep 1s
Screenshot hdr-3-help.png
Hide
Type "q"

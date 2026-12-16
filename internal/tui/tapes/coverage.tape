# The whole CLI surface through the cockpit, on the real shop stack (`sh ../testdata/shop/setup.sh` first):
# a read-only command in the viewer, a form with its exact command, settings with a dry run, a hand-off.
# From a checkout after `make build`:  cd internal/tui/tapes && vhs coverage.tape
Output coverage.gif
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
Screenshot cov-1-cockpit.png
Sleep 400ms

# 1. a read-only command: palette, its name, enter: the output in the viewer
Ctrl+P
Type "ps list"
Sleep 800ms
Screenshot cov-2-palette.png
Enter
Sleep 2s
Screenshot cov-3-viewer-ps.png
Type "/"
Type "queue"
Enter
Sleep 800ms
Screenshot cov-4-viewer-search.png
Escape
Sleep 600ms

# 2. a form: every flag of `stop`, the exact command underneath
Ctrl+P
Type "stop services"
Tab
Sleep 600ms
Down
Type "3"
Sleep 800ms
Screenshot cov-5-form-stop.png
Escape
Sleep 400ms

# 3. a dangerous flag: down --volumes asks first
Ctrl+P
Type "down stop and"
Tab
Sleep 500ms
Screenshot cov-6-form-down.png
Escape
Sleep 400ms

# 4. settings: dry-run, then the same D key shows what down would do and changes nothing
Type ","
Sleep 500ms
Down
Down
Space
Sleep 500ms
Screenshot cov-7-settings.png
Enter
Sleep 600ms
Type "D"
Sleep 1500ms
Type "y"
Sleep 2500ms
Screenshot cov-8-dry-run-down.png
Escape
Sleep 600ms

# dry-run off again
Type ","
Sleep 400ms
Down
Down
Space
Enter
Sleep 600ms

# 5. a hand-off: a shell in the focused service, then back
Ctrl+P
Type "exec execute"
Tab
Sleep 600ms
Screenshot cov-9-form-exec.png
Enter
Sleep 1500ms
Type "echo hello from the container"
Enter
Sleep 800ms
Screenshot cov-10-handoff.png
Type "exit"
Enter
Sleep 1500ms
Screenshot cov-11-back.png
Hide
Type "q"

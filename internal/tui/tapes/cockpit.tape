# Cockpit tour on a real stack (internal/e2e/fixtures/sentences, started with `docker compose up -d`).
# Run from any directory: vhs path/to/cockpit.tape (outputs land in the current directory); needs `make build`.
Output cockpit.gif
Set Shell "bash"
Set FontFamily "JetBrains Mono"
Set FontSize 14
Set Width 1720
Set Height 900
Set Padding 12
Set Theme "Catppuccin Mocha"
Set TypingSpeed 40ms
Env COLORTERM "truecolor"

Hide
Type "export PATH=/workspace/bin:$PATH && cd /workspace/internal/e2e/fixtures/sentences && clear"
Enter
Show

Type "docker-compose tui"
Enter
Sleep 2s
Screenshot projects.png
Enter
Sleep 2s
Screenshot cockpit.png
Type "?"
Sleep 1500ms
Screenshot help.png
Escape
Sleep 400ms
Type "r"
Sleep 600ms
Type "3"
Sleep 3s
Screenshot restart.png
Type "P"
Sleep 800ms
Type "o"
Sleep 1500ms
Type "h"
Sleep 800ms
Type "h"
Sleep 1500ms
Screenshot browser.png
Escape
Sleep 500ms
Type "q"
Sleep 500ms

# Runs in the PowerShell panes, see powershell.go.
#
# When the width changes, PSReadLine (up to 2.4.5 at least) derives the column
# where the input starts from the previous one. That is wrong once the prompt
# was wrapped, and it then draws the input in the wrong place. Printing the
# prompt again makes PSReadLine read the real column.
# Newer versions (2.4.5) are only idle, and so only corrected, while nothing is
# typed yet.
& {
    $null = Register-EngineEvent -SourceIdentifier PowerShell.OnIdle -SupportEvent -Action {
        # Engine events carry no MessageData; the script scope lasts between them.
        $width = [Console]::BufferWidth
        $old = $script:lastWidth
        $script:lastWidth = $width
        if ($null -eq $old) { Clear-History -Id 1 -ErrorAction Ignore } # this script
        if ($null -eq $old -or $width -eq $old) { return }
        try {
            # The prompt's text, including what it prints with Write-Host.
            $text = -join (prompt 6>&1 | ForEach-Object {
                if ($_ -isnot [Management.Automation.InformationRecord]) { $_ }
                elseif ($_.MessageData.NoNewLine) { $_.MessageData.Message }
                else { $_.MessageData.Message + [char]10 }
            })
            $text = $text -replace '\x1b(\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(\x07|\x1b\\))|\r', ''
            # Only a prompt that was wrapped before or is now can be misplaced.
            $last = $text.Substring($text.LastIndexOf([char]10) + 1)
            if ($last.Length * 2 -lt [Math]::Min($old, $width)) { return }

            # Lay out the text from the prompt to the cursor.
            $line = $null
            $cursor = 0
            [Microsoft.PowerShell.PSConsoleReadLine]::GetBufferState([ref]$line, [ref]$cursor)
            $typed = $line.Substring(0, $cursor)
            if ($typed.Contains([string][char]10)) { return }
            $layout = {
                param($width)
                $x = $y = 0
                foreach ($c in ($text + $typed).ToCharArray()) {
                    if ($c -eq [char]10) { $x = 0; $y++; continue }
                    $cells = if ($c -match '[\u1100-\u115f\u2e80-\ua4cf\uac00-\ud7a3\uf900-\ufaff\ufe30-\ufe6f\uff00-\uff60\uffe0-\uffe6]') { 2 } else { 1 }
                    if ($x + $cells -gt $width) { $x = 0; $y++ }
                    $x += $cells
                }
                if ($x -eq $width) { $x = 0; $y++ }
                $x
                $y
            }
            $x, $y = & $layout $width
            $left = [Console]::CursorLeft
            $top = [Console]::CursorTop - $y
            $clear = $top
            if ($x -ne $left) {
                # After a full row the cursor waits on one of its own, and stays
                # there when the text above gets shorter. The prompt then moves
                # down a row: PSReadLine needs the cursor's row unchanged.
                # Any other column means that the prompt was misjudged.
                if ($left -ne 0 -or (& $layout $old)[0] -ne 0) { return }
                $clear--
            }
            if ($clear -lt 0) { return }

            # InvokePrompt finds the right row only with the cursor at the start.
            [Microsoft.PowerShell.PSConsoleReadLine]::SetCursorPosition(0)
            [Console]::SetCursorPosition(0, $clear)
            [Console]::Write([string][char]27 + '[J')
            # A line feed marks the skipped row as not continued by the next.
            if ($clear -ne $top) { [Console]::Write([char]10) }
            [Microsoft.PowerShell.PSConsoleReadLine]::InvokePrompt($null, $top)
            [Microsoft.PowerShell.PSConsoleReadLine]::SetCursorPosition($cursor)
        } catch { }
    }
}

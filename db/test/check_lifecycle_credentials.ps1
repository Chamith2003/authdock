# Run in a dedicated -NoProfile process. Block all external calls.
$ErrorActionPreference = 'Stop'
function Read-Host([string]$Prompt, [switch]$AsSecureString) {
    if (!$AsSecureString) { throw 'Expected a hidden prompt.' }
    $answer = [Security.SecureString]::new()
    foreach ($ch in $answers.Dequeue().ToCharArray()) { $answer.AppendChar($ch) }
    return $answer
}
function psql.exe { $record.calls++; throw 'Reached preflight.' }
function go.exe { $record.calls++; throw 'Reached Go.' }

foreach ($case in 'administrator','restricted','empty','blank','case-sensitive') {
    $inputs = @('a','b','c','d','A')
    $expected = 'All five database roles require different passwords.'
    switch ($case) {
        'administrator' { $inputs[4] = $inputs[3] }
        'restricted' { $inputs[2] = $inputs[0] }
        'empty' { $inputs[4] = ''; $expected = 'Missing database password.' }
        'blank' { $inputs[1] = ' '; $expected = 'Missing database password.' }
        'case-sensitive' { $expected = 'Reached preflight.' }
    }
    $answers = [Collections.Queue]::new($inputs)
    $record = @{ calls = 0 }
    $failure = $null
    try {
        & "$PSScriptRoot/run_lifecycle.ps1" -InstanceId ([guid]::NewGuid()) | Out-Null
    } catch { $failure = $_.Exception.Message }
    if ($failure -cne $expected -or $record.calls -ne [int]($case -eq 'case-sensitive') -or
        (Get-ChildItem Env: | Where-Object { $_.Name -match '^(PG|AUTHDOCK_TEST_|DB_)' })) {
        throw "Credential validation or cleanup failed for $case."
    }
}
Write-Output 'PASS: five-role password validation, early rejection and cleanup'

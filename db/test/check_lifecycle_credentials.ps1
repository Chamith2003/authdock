# Run in a dedicated -NoProfile process. Block all external calls.
$ErrorActionPreference = 'Stop'
function Read-Host([string]$Prompt, [switch]$AsSecureString) {
    if (!$AsSecureString) { throw 'Expected a hidden prompt.' }
    $answer = [Security.SecureString]::new()
    foreach ($ch in $answers.Dequeue().ToCharArray()) { $answer.AppendChar($ch) }
    return $answer
}
function psql.exe {
    $record.calls++
    if ($args -notcontains 'db/test/preflight.sql' -or $args -notcontains 'expected_port=49157' -or
        $args -notcontains "instance_id=$instance" -or ($args -match 'fixture')) {
        throw 'Unexpected command before preflight.'
    }
    throw 'Reached preflight.'
}
function go.exe { $record.calls++; throw 'Reached Go.' }

$runner = Get-Command "$PSScriptRoot/run_lifecycle.ps1"
if (!$runner.Parameters['Port'].ParameterSets.Values.IsMandatory) { throw 'Port must be mandatory.' }

foreach ($case in 'administrator','restricted','router','empty','blank','case-sensitive') {
    $inputs = @('a','b','c','d','e','A')
    $expected = 'All six database roles require different passwords.'
    switch ($case) {
        'administrator' { $inputs[5] = $inputs[4] }
        'router' { $inputs[4] = $inputs[0] }
        'restricted' { $inputs[2] = $inputs[0] }
        'empty' { $inputs[4] = ''; $expected = 'Missing database password.' }
        'blank' { $inputs[1] = ' '; $expected = 'Missing database password.' }
        'case-sensitive' { $expected = 'Reached preflight.' }
    }
    $answers = [Collections.Queue]::new($inputs)
    $record = @{ calls = 0 }
    $failure = $null
    $instance = [guid]::NewGuid()
    try {
        & "$PSScriptRoot/run_lifecycle.ps1" -Port 49157 -InstanceId $instance | Out-Null
    } catch { $failure = $_.Exception.Message }
    if ($failure -cne $expected -or $record.calls -ne [int]($case -eq 'case-sensitive') -or
        (Get-ChildItem Env: | Where-Object { $_.Name -match '^(PG|AUTHDOCK_TEST_|DB_)' })) {
        throw "Credential validation or cleanup failed for $case."
    }
}
Write-Output 'PASS: six-role password validation, early rejection and cleanup'

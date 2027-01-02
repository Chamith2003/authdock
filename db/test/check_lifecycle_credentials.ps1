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
    if ($case -eq 'mismatch') { throw 'Wrong registered instance.' }
    throw 'Reached preflight.'
}
function go.exe { $record.calls++; throw 'Reached Go.' }

$runner = Get-Command "$PSScriptRoot/run_lifecycle.ps1"
if (!$runner.Parameters['Port'].ParameterSets.Values.IsMandatory) { throw 'Port must be mandatory.' }

if (!$runner.Parameters['InstanceId'].ParameterSets.Values.IsMandatory) { throw 'Instance ID must be mandatory.' }
foreach ($id in '', 'malformed', [guid]::Empty) {
    $answers = [Collections.Queue]::new()
    $record = @{ calls = 0 }
    $rejected = $false
    try { & $runner -Port 49157 -InstanceId $id | Out-Null } catch { $rejected = $true }
    if (!$rejected -or $record.calls) { throw 'Invalid instance reached external command.' }
}
foreach ($case in 'mismatch','administrator','restricted','router','empty','blank','case-sensitive') {
    $inputs = @('a','b','c','d','e','A')
    $expected = 'All six database roles require different passwords.'
    switch ($case) {
        'administrator' { $inputs[5] = $inputs[4] }
        'router' { $inputs[4] = $inputs[0] }
        'restricted' { $inputs[2] = $inputs[0] }
        'empty' { $inputs[4] = ''; $expected = 'Missing database password.' }
        'blank' { $inputs[1] = ' '; $expected = 'Missing database password.' }
        'mismatch' { $expected = 'Wrong registered instance.' }
        'case-sensitive' { $expected = 'Reached preflight.' }
    }
    $answers = [Collections.Queue]::new($inputs)
    $record = @{ calls = 0 }
    $env:ROUTING_DB_PASSWORD = 'synthetic'
    $failure = $null
    $instance = [guid]::NewGuid()
    try {
        & "$PSScriptRoot/run_lifecycle.ps1" -Port 49157 -InstanceId $instance | Out-Null
    } catch { $failure = $_.Exception.Message }
    if ($failure -cne $expected -or $record.calls -ne [int]($case -in 'case-sensitive','mismatch') -or
        (Get-ChildItem Env: | Where-Object { $_.Name -match '^(PG|AUTHDOCK_TEST_|DB_|ROUTING_DB_)' })) {
        throw "Credential validation or cleanup failed for $case."
    }
}
Write-Output 'PASS: six-role password validation, early rejection and cleanup'

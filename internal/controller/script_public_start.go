package controller

import (
	"strings"

	"github.com/itihey/tikuAdapter/internal/service"
)

// Published GETs return only this compatibility program. Previously copied
// PowerShell commands execute it to send an explicit start request; previewing
// the URL does not issue an exchange token. The optional owner capability has
// already been checked against this exact address before it can be echoed.
func buildPublicScriptStart(address, capability string) string {
	if !service.ScriptLauncherAddressAllowed(address) || strings.ContainsAny(address, "\r\n") {
		return ""
	}
	headers := "$q.Headers.Add('" + service.ScriptStartHeader + "','" + service.ScriptStartHeaderValue + "');"
	if capability != "" {
		headers += "$q.Headers.Add('" + service.ScriptLauncherHeader + "','" + escapePowerShellSingleQuoted(capability) + "');"
	}
	// Use PowerShell 2-compatible primitives for previously published commands.
	// Setting ContentLength is required for a bodyless HttpWebRequest POST.
	return "& {$ErrorActionPreference='Stop';try{[Net.ServicePointManager]::SecurityProtocol=[Net.ServicePointManager]::SecurityProtocol -bor 3072}catch{};" +
		"$q=[Net.HttpWebRequest]::Create('" + escapePowerShellSingleQuoted(address) +
		"');$q.Method='POST';$q.ContentLength=0;$q.AllowAutoRedirect=$false;$q.Timeout=15000;$q.ReadWriteTimeout=15000;" +
		headers + "$r=$null;$body=$null;$errMsg=$null;" +
		"try{$r=$q.GetResponse()}catch{$e=$_.Exception;while($e -and !$r){if($e.Message){$errMsg=$e.Message};if($e.Response){$r=$e.Response};$e=$e.InnerException}};" +
		"if(!$r){if($errMsg){throw $errMsg};throw 'Script start rejected'};" +
		"try{$s=New-Object IO.StreamReader($r.GetResponseStream());try{$body=$s.ReadToEnd()}finally{$s.Close()}}finally{$r.Close()};" +
		"if([int]$r.StatusCode -ne 200){if($body -match '\"message\":\"([^\"]+)\"'){throw $Matches[1]};throw 'Script start rejected'};iex $body}"
}

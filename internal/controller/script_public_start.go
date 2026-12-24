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
	return "& {$ErrorActionPreference='Stop';$q=[Net.HttpWebRequest]::Create('" + escapePowerShellSingleQuoted(address) +
		"');$q.Method='POST';$q.ContentLength=0;$q.AllowAutoRedirect=$false;$q.Timeout=15000;$q.ReadWriteTimeout=15000;" +
		headers + "$r=$q.GetResponse();try{if([int]$r.StatusCode -ne 200){throw 'Script start rejected'};" +
		"$s=New-Object IO.StreamReader($r.GetResponseStream());try{$body=$s.ReadToEnd()}finally{$s.Close()}}finally{$r.Close()};iex $body}"
}

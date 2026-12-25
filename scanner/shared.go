package main

import "github.com/sparecycles/sparecycles/internal/projcheck"

// Reading a repository's own files is shared with the service and the listing job.
type (
	repoInfo = projcheck.Repo
	policy   = projcheck.Policy
)

var (
	classify          = projcheck.Classify
	clip              = projcheck.Clip
	isRetailMainDOL   = projcheck.IsRetailMainDOL
	dtkInputSHA       = projcheck.DTKInputSHA
	dtkRevision       = projcheck.DTKRevision
	round2            = projcheck.Round2
	platformName      = projcheck.PlatformName
	guessConsole      = projcheck.GuessConsole
	gameName          = projcheck.GameName
	firstProse        = projcheck.FirstProse
	regionFromVersion = projcheck.RegionFromVersion
	styleFor          = projcheck.StyleFor
	makeID            = projcheck.MakeID
	serialRe          = projcheck.SerialRe
)

const gexForkAIEvidence = projcheck.GexForkAIEvidence

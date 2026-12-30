//go:build !linux

// SPDX-License-Identifier: AGPL-3.0-or-later
package homeserver

import "time"

type processSampler struct{}

func newProcessSampler() *processSampler                           { return &processSampler{} }
func (*processSampler) sample(string, time.Time) []processActivity { return nil }

type smbMeter struct{}

func (*smbMeter) sample(string, int64, bool) *appTransfer { return nil }

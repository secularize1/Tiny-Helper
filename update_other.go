//go:build !windows

package main

import "errors"

func startNativeUpdate(plan updatePlan) error { return errors.New("当前平台不支持原位更新") }

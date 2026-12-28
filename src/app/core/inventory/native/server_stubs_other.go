//go:build !windows

package native

import (
	"context"
	"fmt"
)

const (
	ProductTypeWorkstation = "WinNT"
	ProductTypeServerNT    = "ServerNT"
	ProductTypeLanmanNT    = "LanmanNT"
)

type ServerHardware struct{}
type HyperVInventory struct{}
type ClusterInventory struct{}
type StorageRDSInventory struct{}

func CollectServerHardware(_ context.Context) ServerHardware       { return ServerHardware{} }
func CollectHyperVInventario(_ context.Context) HyperVInventory     { return HyperVInventory{} }
func CollectClusterInventario(_ context.Context) ClusterInventory   { return ClusterInventory{} }
func CollectStorageRDSInventario(_ context.Context) StorageRDSInventory { return StorageRDSInventory{} }

// StartupItemTarget / SetStartupItemEnabled / SetScheduledTaskState são stubs fora do Windows.
type StartupItemTarget struct {
	Type   string `json:"type"`
	Name   string `json:"name"`
	Source string `json:"source"`
	Hive   string `json:"hive"`
}

type ScheduledTaskEdit struct {
	TriggerType  string `json:"triggerType"`
	Time         string `json:"time"`
	DaysOfWeek   []int  `json:"daysOfWeek"`
	DaysInterval int    `json:"daysInterval"`
	ActionPath   string `json:"actionPath"`
	ActionArgs   string `json:"actionArgs"`
}

func SetStartupItemEnabled(_ bool, _ StartupItemTarget) error {
	return fmt.Errorf("startup items não suportados nesta plataforma")
}

func SetScheduledTaskState(_ context.Context, _ bool, _, _ string) error {
	return fmt.Errorf("scheduled tasks não suportadas nesta plataforma")
}

func RunScheduledTask(_ context.Context, _, _ string) error {
	return fmt.Errorf("scheduled tasks não suportadas nesta plataforma")
}

func DeleteScheduledTask(_ context.Context, _, _ string) error {
	return fmt.Errorf("scheduled tasks não suportadas nesta plataforma")
}

func EditScheduledTask(_ context.Context, _, _ string, _ ScheduledTaskEdit) error {
	return fmt.Errorf("scheduled tasks não suportadas nesta plataforma")
}

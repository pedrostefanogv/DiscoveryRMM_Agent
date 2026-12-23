//go:build windows

package native

import (
	"encoding/binary"
	"fmt"

	"golang.org/x/sys/windows"
)

// NVMe SMART / Health Information (Log Identifier 02h) via
// IOCTL_STORAGE_QUERY_PROPERTY. O StorageReliabilityCounter do Windows pode
// não devolver PowerOnHours para NVMe (ex.: Samsung 980); nesses discos o
// fallback ATA SMART (atributo 9) também não se aplica. O campo POH do log
// NVMe fica nos bytes 128..143 e é um inteiro little-endian de 128 bits.
const (
	nvmeIoctlStorageQueryProperty             = 0x002D1400
	nvmeStorageDeviceProtocolSpecificProperty = 50
	nvmePropertyStandardQuery                 = 0
	nvmeProtocolTypeNvme                      = 3
	nvmeDataTypeLogPage                       = 2
	nvmeLogPageHealthInfo                     = 0x02
	nvmeProtocolDataOffset                    = 40
	nvmeHealthInfoLogLength                   = 512
	nvmeQueryHeaderLength                     = 8
	nvmeHealthPayloadOffset                   = nvmeQueryHeaderLength + nvmeProtocolDataOffset
	nvmeHealthQueryLength                     = nvmeHealthPayloadOffset + nvmeHealthInfoLogLength
	nvmePowerOnHoursOffset                    = 128
	nvmePowerOnHoursWidth                     = 16
)

// buildNvmeHealthLogQuery monta STORAGE_PROPERTY_QUERY + STORAGE_PROTOCOL_SPECIFIC_DATA
// + buffer de 512 bytes, no layout usado pelo IOCTL de consulta de propriedade.
func buildNvmeHealthLogQuery() []byte {
	buf := make([]byte, nvmeHealthQueryLength)
	put := binary.LittleEndian.PutUint32
	put(buf[0:4], nvmeStorageDeviceProtocolSpecificProperty)
	put(buf[4:8], nvmePropertyStandardQuery)
	put(buf[8:12], nvmeProtocolTypeNvme)
	put(buf[12:16], nvmeDataTypeLogPage)
	put(buf[16:20], nvmeLogPageHealthInfo)
	// ProtocolDataRequestSubValue (20:24) e os subvalores estendidos ficam zero.
	put(buf[24:28], nvmeProtocolDataOffset)
	put(buf[28:32], nvmeHealthInfoLogLength)
	return buf
}

// nvmePowerOnHoursFromQueryResponse lê o payload do descriptor devolvido no
// mesmo buffer. Alguns drivers não atualizam ProtocolDataOffset/Length; nesse
// caso os campos continuam com os valores da consulta (40/512), e se vierem
// zerados/ inválidos usamos o layout fixo logo após os headers.
func nvmePowerOnHoursFromQueryResponse(buf []byte) (int, bool) {
	if len(buf) < nvmeHealthPayloadOffset {
		return 0, false
	}
	start := nvmeHealthPayloadOffset
	length := len(buf) - start
	if len(buf) >= 32 {
		offset := int(binary.LittleEndian.Uint32(buf[24:28]))
		declared := int(binary.LittleEndian.Uint32(buf[28:32]))
		candidate := nvmeQueryHeaderLength + offset
		if offset >= nvmeProtocolDataOffset && declared >= nvmePowerOnHoursOffset+nvmePowerOnHoursWidth && candidate >= nvmeHealthPayloadOffset && candidate <= len(buf) && declared <= len(buf)-candidate {
			start = candidate
			length = declared
		}
	}
	return parseNvmePowerOnHours(buf[start : start+length])
}

// parseNvmePowerOnHours extrai o inteiro de 128 bits little-endian de POH.
// Valores que não caibam em int (parte alta != 0) são rejeitados em vez de
// truncados; zero é um valor medido válido (disco novo), mas os chamadores só
// preenchem o campo quando o valor é positivo.
func parseNvmePowerOnHours(log []byte) (int, bool) {
	if len(log) < nvmePowerOnHoursOffset+nvmePowerOnHoursWidth {
		return 0, false
	}
	lo := binary.LittleEndian.Uint64(log[nvmePowerOnHoursOffset : nvmePowerOnHoursOffset+8])
	hi := binary.LittleEndian.Uint64(log[nvmePowerOnHoursOffset+8 : nvmePowerOnHoursOffset+nvmePowerOnHoursWidth])
	if hi != 0 || lo > uint64(^uint(0)>>1) {
		return 0, false
	}
	return int(lo), true
}

// readNvmePowerOnHours consulta o log SMART/Health do PhysicalDriveN.
func readNvmePowerOnHours(diskIndex int) (int, bool) {
	path, err := windows.UTF16PtrFromString(fmt.Sprintf(`\\.\PhysicalDrive%d`, diskIndex))
	if err != nil {
		return 0, false
	}
	handle, err := windows.CreateFile(path, windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE, nil, windows.OPEN_EXISTING, 0, 0)
	if err != nil {
		return 0, false
	}
	defer windows.CloseHandle(handle)

	buf := buildNvmeHealthLogQuery()
	var returned uint32
	if err := windows.DeviceIoControl(handle, nvmeIoctlStorageQueryProperty,
		&buf[0], uint32(len(buf)), &buf[0], uint32(len(buf)), &returned, nil); err != nil {
		return 0, false
	}
	return nvmePowerOnHoursFromQueryResponse(buf)
}

func readDiskPowerOnHoursWith(diskIndex int, ata func(int) int, nvme func(int) (int, bool)) (int, bool) {
	if hours := ata(diskIndex); hours > 0 {
		return hours, true
	}
	return nvme(diskIndex)
}

// ReadDiskPowerOnHours devolve as horas ligadas de um disco físico, tentando
// primeiro o atributo ATA SMART 9 (SATA) e depois o log SMART/Health do NVMe.
// É exportada para o coletor de sensores SmartStatus usar o mesmo caminho do
// inventário — não depender do StorageReliabilityCounter, que pode vir vazio.
func ReadDiskPowerOnHours(diskIndex int) (int, bool) {
	if diskIndex < 0 {
		return 0, false
	}
	return readDiskPowerOnHoursWith(diskIndex, readSmartPowerOnHours, readNvmePowerOnHours)
}

package printer

import (
	"fmt"
	"syscall"
	"unsafe"
)

var (
	winspool          = syscall.NewLazyDLL("winspool.drv")
	procOpenPrinter   = winspool.NewProc("OpenPrinterW")
	procClosePrinter  = winspool.NewProc("ClosePrinter")
	procStartDoc      = winspool.NewProc("StartDocPrinterW")
	procEndDoc        = winspool.NewProc("EndDocPrinter")
	procStartPage     = winspool.NewProc("StartPagePrinter")
	procEndPage       = winspool.NewProc("EndPagePrinter")
	procWritePrinter  = winspool.NewProc("WritePrinter")
	procEnumPrinters  = winspool.NewProc("EnumPrintersW")
)

type DOC_INFO_1 struct {
	DocName    *uint16
	OutputFile *uint16
	Datatype   *uint16
}

type PRINTER_INFO_2 struct {
	ServerName         *uint16
	PrinterName        *uint16
	ShareName          *uint16
	PortName           *uint16
	DriverName         *uint16
	Comment            *uint16
	Location           *uint16
	DevMode            uintptr
	SepFile            *uint16
	PrintProcessor     *uint16
	Datatype           *uint16
	Parameters         *uint16
	SecurityDescriptor uintptr
	Attributes         uint32
	Priority           uint32
	DefaultPriority    uint32
	StartTime          uint32
	UntilTime          uint32
	Status             uint32
	CJobs              uint32
	AveragePPM         uint32
}

// SendRawBytes sends raw bytes directly to the specified printer using the Windows Print Spooler (RAW mode).
func SendRawBytes(printerName string, docTitle string, data []byte) error {
	pNamePtr, err := syscall.UTF16PtrFromString(printerName)
	if err != nil {
		return fmt.Errorf("invalid printer name: %w", err)
	}

	var hPrinter uintptr
	r1, _, err := procOpenPrinter.Call(
		uintptr(unsafe.Pointer(pNamePtr)),
		uintptr(unsafe.Pointer(&hPrinter)),
		0,
	)
	if r1 == 0 {
		return fmt.Errorf("OpenPrinter failed for '%s': %w", printerName, err)
	}
	defer procClosePrinter.Call(hPrinter)

	docTitlePtr, _ := syscall.UTF16PtrFromString(docTitle)
	rawTypePtr, _ := syscall.UTF16PtrFromString("RAW")

	docInfo := DOC_INFO_1{
		DocName:    docTitlePtr,
		OutputFile: nil,
		Datatype:   rawTypePtr,
	}

	r1, _, err = procStartDoc.Call(
		hPrinter,
		1,
		uintptr(unsafe.Pointer(&docInfo)),
	)
	if r1 == 0 {
		return fmt.Errorf("StartDocPrinter failed: %w", err)
	}
	defer procEndDoc.Call(hPrinter)

	r1, _, err = procStartPage.Call(hPrinter)
	if r1 == 0 {
		return fmt.Errorf("StartPagePrinter failed: %w", err)
	}
	defer procEndPage.Call(hPrinter)

	var bytesWritten uint32
	r1, _, err = procWritePrinter.Call(
		hPrinter,
		uintptr(unsafe.Pointer(&data[0])),
		uintptr(len(data)),
		uintptr(unsafe.Pointer(&bytesWritten)),
	)
	if r1 == 0 {
		return fmt.Errorf("WritePrinter failed: %w", err)
	}

	if int(bytesWritten) != len(data) {
		return fmt.Errorf("wrote only %d of %d bytes", bytesWritten, len(data))
	}

	return nil
}

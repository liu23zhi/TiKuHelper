[CmdletBinding()]
param(
    [switch]$List,
    [string]$DevicePath
)

Set-StrictMode -Version 2.0
$ErrorActionPreference = 'Stop'

if (-not ('HidKeyboardTest.Ch552Hid' -as [type])) {
    Add-Type -TypeDefinition @'
using System;
using System.ComponentModel;
using System.Runtime.InteropServices;
using Microsoft.Win32.SafeHandles;

namespace HidKeyboardTest {
    public sealed class Ch552Device {
        public string Path;
        public ushort VendorId;
        public ushort ProductId;
        public ushort UsagePage;
        public ushort Usage;
        public ushort InputReportByteLength;
        public ushort OutputReportByteLength;
        public ushort FeatureReportByteLength;
        public bool Compatible;
    }

    public static class Ch552Hid {
        private const ushort ExpectedVendorId = 0x1209;
        private const ushort ExpectedProductId = 0xC55D;
        private static readonly byte[] BootloaderSignature = new byte[] { 0x43, 0x48, 0x35, 0x35, 0x32, 0x49, 0x53, 0x50 };
        private const uint DigcfPresent = 0x00000002;
        private const uint DigcfDeviceInterface = 0x00000010;
        private const uint GenericRead = 0x80000000;
        private const uint GenericWrite = 0x40000000;
        private const uint FileShareRead = 0x00000001;
        private const uint FileShareWrite = 0x00000002;
        private const uint OpenExisting = 3;
        private const int HidpStatusSuccess = 0x00110000;
        private static readonly IntPtr InvalidHandleValue = new IntPtr(-1);
        private static readonly Guid HidGuid;

        [StructLayout(LayoutKind.Sequential)]
        private struct SpDeviceInterfaceData {
            public int cbSize;
            public Guid InterfaceClassGuid;
            public int Flags;
            public IntPtr Reserved;
        }

        [StructLayout(LayoutKind.Sequential)]
        private struct HiddAttributes {
            public int Size;
            public ushort VendorID;
            public ushort ProductID;
            public ushort VersionNumber;
        }

        [StructLayout(LayoutKind.Sequential)]
        private struct HidpCaps {
            public ushort Usage;
            public ushort UsagePage;
            public ushort InputReportByteLength;
            public ushort OutputReportByteLength;
            public ushort FeatureReportByteLength;
            [MarshalAs(UnmanagedType.ByValArray, SizeConst = 17)]
            public ushort[] Reserved;
            public ushort NumberLinkCollectionNodes;
            public ushort NumberInputButtonCaps;
            public ushort NumberInputValueCaps;
            public ushort NumberInputDataIndices;
            public ushort NumberOutputButtonCaps;
            public ushort NumberOutputValueCaps;
            public ushort NumberOutputDataIndices;
            public ushort NumberFeatureButtonCaps;
            public ushort NumberFeatureValueCaps;
            public ushort NumberFeatureDataIndices;
        }

        [DllImport("hid.dll", CharSet = CharSet.Unicode)]
        private static extern void HidD_GetHidGuid(out Guid HidGuid);

        [DllImport("hid.dll", SetLastError = true)]
        [return: MarshalAs(UnmanagedType.Bool)]
        private static extern bool HidD_GetAttributes(IntPtr HidDeviceObject, ref HiddAttributes Attributes);

        [DllImport("hid.dll", SetLastError = true)]
        [return: MarshalAs(UnmanagedType.Bool)]
        private static extern bool HidD_GetPreparsedData(IntPtr HidDeviceObject, out IntPtr PreparsedData);

        [DllImport("hid.dll", SetLastError = true)]
        [return: MarshalAs(UnmanagedType.Bool)]
        private static extern bool HidD_FreePreparsedData(IntPtr PreparsedData);

        [DllImport("hid.dll", SetLastError = true)]
        private static extern int HidP_GetCaps(IntPtr PreparsedData, out HidpCaps Capabilities);

        [DllImport("hid.dll", SetLastError = true)]
        [return: MarshalAs(UnmanagedType.Bool)]
        private static extern bool HidD_GetFeature(IntPtr HidDeviceObject, byte[] ReportBuffer, uint ReportBufferLength);

        [DllImport("hid.dll", SetLastError = true)]
        [return: MarshalAs(UnmanagedType.Bool)]
        private static extern bool HidD_SetFeature(IntPtr HidDeviceObject, byte[] ReportBuffer, uint ReportBufferLength);

        [DllImport("setupapi.dll", SetLastError = true)]
        private static extern IntPtr SetupDiGetClassDevs(ref Guid ClassGuid, IntPtr Enumerator, IntPtr hwndParent, uint Flags);

        [DllImport("setupapi.dll", SetLastError = true)]
        [return: MarshalAs(UnmanagedType.Bool)]
        private static extern bool SetupDiEnumDeviceInterfaces(IntPtr DeviceInfoSet, IntPtr DeviceInfoData, ref Guid InterfaceClassGuid, uint MemberIndex, ref SpDeviceInterfaceData DeviceInterfaceData);

        [DllImport("setupapi.dll", CharSet = CharSet.Unicode, SetLastError = true)]
        [return: MarshalAs(UnmanagedType.Bool)]
        private static extern bool SetupDiGetDeviceInterfaceDetail(IntPtr DeviceInfoSet, ref SpDeviceInterfaceData DeviceInterfaceData, IntPtr DeviceInterfaceDetailData, uint DeviceInterfaceDetailDataSize, out uint RequiredSize, IntPtr DeviceInfoData);

        [DllImport("setupapi.dll", SetLastError = true)]
        [return: MarshalAs(UnmanagedType.Bool)]
        private static extern bool SetupDiDestroyDeviceInfoList(IntPtr DeviceInfoSet);

        [DllImport("kernel32.dll", CharSet = CharSet.Unicode, SetLastError = true)]
        private static extern IntPtr CreateFile(string FileName, uint DesiredAccess, uint ShareMode, IntPtr SecurityAttributes, uint CreationDisposition, uint FlagsAndAttributes, IntPtr TemplateFile);

        [DllImport("kernel32.dll", SetLastError = true)]
        [return: MarshalAs(UnmanagedType.Bool)]
        private static extern bool CloseHandle(IntPtr Handle);

        static Ch552Hid() {
            HidD_GetHidGuid(out HidGuid);
        }

        private static IntPtr Open(string path, uint access) {
            return CreateFile(path, access, FileShareRead | FileShareWrite, IntPtr.Zero, OpenExisting, 0, IntPtr.Zero);
        }

        private static string GetPath(IntPtr infoSet, ref SpDeviceInterfaceData interfaceData) {
            uint required;
            SetupDiGetDeviceInterfaceDetail(infoSet, ref interfaceData, IntPtr.Zero, 0, out required, IntPtr.Zero);
            if (required == 0) return null;
            IntPtr detail = Marshal.AllocHGlobal((int)required);
            try {
                // The fixed header is 8 bytes on x64 and 6 bytes on x86 for the W form.
                Marshal.WriteInt32(detail, IntPtr.Size == 8 ? 8 : 6);
                uint ignored;
                if (!SetupDiGetDeviceInterfaceDetail(infoSet, ref interfaceData, detail, required, out ignored, IntPtr.Zero)) return null;
                // DevicePath immediately follows the 4-byte cbSize field. The
                // x64 value of cbSize is 8, but that is the structure's fixed
                // size, not the offset of the variable-length WCHAR array.
                return Marshal.PtrToStringUni(IntPtr.Add(detail, 4));
            }
            finally {
                Marshal.FreeHGlobal(detail);
            }
        }

        public static Ch552Device[] Enumerate() {
            Guid hidGuid = HidGuid;
            IntPtr infoSet = SetupDiGetClassDevs(ref hidGuid, IntPtr.Zero, IntPtr.Zero, DigcfPresent | DigcfDeviceInterface);
            if (infoSet == IntPtr.Zero || infoSet == InvalidHandleValue) throw new Win32Exception(Marshal.GetLastWin32Error(), "SetupDiGetClassDevs failed.");
            var result = new System.Collections.Generic.List<Ch552Device>();
            try {
                for (uint index = 0; ; index++) {
                    var interfaceData = new SpDeviceInterfaceData();
                    interfaceData.cbSize = Marshal.SizeOf(typeof(SpDeviceInterfaceData));
                    if (!SetupDiEnumDeviceInterfaces(infoSet, IntPtr.Zero, ref hidGuid, index, ref interfaceData)) {
                        int error = Marshal.GetLastWin32Error();
                        if (error == 259) break;
                        throw new Win32Exception(error, "SetupDiEnumDeviceInterfaces failed.");
                    }
                    string path = GetPath(infoSet, ref interfaceData);
                    if (String.IsNullOrEmpty(path)) continue;
                    IntPtr handle = Open(path, 0);
                    if (handle == InvalidHandleValue) continue;
                    try {
                        var attributes = new HiddAttributes();
                        attributes.Size = Marshal.SizeOf(typeof(HiddAttributes));
                        if (!HidD_GetAttributes(handle, ref attributes)) continue;
                        if (attributes.VendorID != ExpectedVendorId || attributes.ProductID != ExpectedProductId) continue;
                        IntPtr preparsed;
                        if (!HidD_GetPreparsedData(handle, out preparsed)) continue;
                        try {
                            HidpCaps caps;
                            if (HidP_GetCaps(preparsed, out caps) != HidpStatusSuccess) continue;
                            // Windows includes the implicit report-ID byte even when the
                            // descriptor has no Report ID item.
                            bool compatible = caps.FeatureReportByteLength == BootloaderSignature.Length + 1;
                            result.Add(new Ch552Device {
                                Path = path,
                                VendorId = attributes.VendorID,
                                ProductId = attributes.ProductID,
                                UsagePage = caps.UsagePage,
                                Usage = caps.Usage,
                                InputReportByteLength = caps.InputReportByteLength,
                                OutputReportByteLength = caps.OutputReportByteLength,
                                FeatureReportByteLength = caps.FeatureReportByteLength,
                                Compatible = compatible
                            });
                        }
                        finally {
                            HidD_FreePreparsedData(preparsed);
                        }
                    }
                    finally {
                        CloseHandle(handle);
                    }
                }
            }
            finally {
                SetupDiDestroyDeviceInfoList(infoSet);
            }
            return result.ToArray();
        }

        public static void SendTrigger(string path) {
            // Keep the keyboard collection non-exclusive. Windows expects the
            // implicit zero report-ID byte before the eight-byte feature payload.
            // Zero desired access lets the Windows HID class keep its normal
            // keyboard handle while this process uses the shared collection.
            IntPtr handle = Open(path, 0);
            if (handle == InvalidHandleValue) throw new Win32Exception(Marshal.GetLastWin32Error(), "Unable to open the HID collection.");
            try {
                byte[] response = new byte[BootloaderSignature.Length + 1];
                if (!HidD_GetFeature(handle, response, (uint)response.Length)) throw new Win32Exception(Marshal.GetLastWin32Error(), "HidD_GetFeature failed; the device did not expose the CH552 bootloader feature.");
                for (int i = 0; i < BootloaderSignature.Length; i++) {
                    if (response[i + 1] != BootloaderSignature[i]) throw new InvalidOperationException("The selected HID device did not return the CH552ISP capability signature; refusing to trigger bootloader mode.");
                }
                response[0] = 0;
                for (int i = 0; i < BootloaderSignature.Length; i++) response[i + 1] = BootloaderSignature[i];
                if (!HidD_SetFeature(handle, response, (uint)response.Length)) throw new Win32Exception(Marshal.GetLastWin32Error(), "HidD_SetFeature failed.");
            }
            finally {
                if (handle != InvalidHandleValue) CloseHandle(handle);
            }
        }
    }
}
'@
}

$devices = @([HidKeyboardTest.Ch552Hid]::Enumerate() | Where-Object { $_.Compatible })

if ($List) {
    if ($devices.Count -eq 0) {
        Write-Output 'No compatible CH552 HID keyboard was found.'
        exit 0
    }
    $devices | Select-Object VendorId, ProductId, UsagePage, Usage, InputReportByteLength, OutputReportByteLength, FeatureReportByteLength, Path | Format-List
    exit 0
}

if ($DevicePath) {
    $selected = @($devices | Where-Object { $_.Path -ceq $DevicePath })
    if ($selected.Count -ne 1) {
        throw "The supplied -DevicePath does not identify one compatible CH552 HID keyboard. Use -List to inspect paths."
    }
}
elseif ($devices.Count -eq 1) {
    $selected = @($devices[0])
}
elseif ($devices.Count -eq 0) {
    throw 'No compatible CH552 HID keyboard was found. Use -List to inspect detected devices.'
}
else {
    throw "Multiple compatible CH552 HID keyboards were found. Refusing to choose one; rerun with -DevicePath <exact path>."
}

[HidKeyboardTest.Ch552Hid]::SendTrigger($selected[0].Path)
Write-Output 'Bootloader trigger report sent. This confirms only that Windows accepted the HID write; it does not prove that the CH552 bootloader enumerated.'

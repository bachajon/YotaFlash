# Uses the user-installed Techstream 18 database decompression API.
# Read-only source access; writes an expanded reference table, never CAN traffic.
$ErrorActionPreference='Stop'
Add-Type -TypeDefinition @'
using System;
using System.IO;
using System.Runtime.InteropServices;
public static class ExpandCatalog {
 [DllImport(@"C:\Program Files (x86)\Toyota Diagnostics\Techstream\bin\DataCompress_DT.DLL",EntryPoint="_DataDecode@12",CallingConvention=CallingConvention.StdCall)]
 static extern uint Decode(byte[] src,uint length,byte[] dest);
 [DllImport(@"C:\Program Files (x86)\Toyota Diagnostics\Techstream\bin\DataCompress_DT.DLL",EntryPoint="_GetCompressVersion@0",CallingConvention=CallingConvention.StdCall)]
 static extern uint Version();
 public static string Run() {
  string file=@"C:\Program Files (x86)\Toyota Diagnostics\Techstream\NA\DB\M_English.ddb";
  byte[] raw=File.ReadAllBytes(file); int offset=BitConverter.ToInt32(raw,36);
  if(offset<40 || raw[offset]!=0 || raw[offset+1]!=1) throw new Exception("Unexpected string table header");
  int count=BitConverter.ToInt32(raw,offset+2),size=BitConverter.ToInt32(raw,offset+6);
  if(size<4 || offset+10+size>raw.Length) throw new Exception("Invalid compressed bounds");
  byte[] compressed=new byte[size]; Array.Copy(raw,offset+10,compressed,0,size);
  int expanded=BitConverter.ToInt32(compressed,0);
  if(expanded<=0 || expanded>100000000) throw new Exception("Invalid expanded size");
  byte[] result=new byte[expanded];uint got=Decode(compressed,(uint)size,result);
  if(got!=expanded) throw new Exception("Decoded length "+got+" expected "+expanded);
  File.WriteAllBytes(@"C:\Users\Public\Documents\yotaflash-M_English-table.bin",result);
  return "Compression version "+Version().ToString("X8")+"; strings "+count+"; bytes "+got;
 }
}
'@
[ExpandCatalog]::Run()

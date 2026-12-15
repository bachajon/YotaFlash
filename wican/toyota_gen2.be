# Toyota Denso Gen-2 reflash (2GR-FKS P5-CAN ECM: engine and TCM cores) for
# the WiCAN Pro script engine's flash_* bindings.
#
# YotaFlash stages each part's records on the SD card and starts this script
# with POST /api/scripts/run {"path": ..., "async": true, "params": {...}}.
# The sequence is Toyota's CUW update as YotaFlash's ProgramCUW sends it
# (internal/ecu/cuw_update.go), which matched Techstream's T-0034-18 and
# T-0023-20 messages one for one and ran on the bench ECMs at 300 us per frame:
#
#   identify  10 03, 23 15 01 (0x1000/36, end-36/36, 0x3082/2), 10 01 per part
#   gateway   AE 5F: detect with 3E / 3E 00; legacy 27 51/52 AES, then 10 60
#             (binary-derived and virtual-tested; not yet verified in a vehicle)
#   arm       10 02 to 0x701 and 0x700; 27 01/02 on
#             each (key = seed XOR 00 60 60 00, 480 ms after the seed);
#             A0 27 x3 on 0x720; 31 01 10 03 to each; no 0x1C4 for 1.2 s
#   per part  login 00, 00, setup, kind, password; 3C; 76 memory map;
#             42 0000 last FF; records (50 polls, busy 40);
#             17 0000 last FF; records again (50 polls, busy 20);
#             65 on the TCM
#   end       80 on 0x720
#
# A BIN (one core: <part>_kind "bin") is written as YotaFlash's ProgramBIN does
# (internal/ecu/program.go): the same identify, arm and login, then
#   3C, 05, 75 (each answered or not), 76 memory map; 05;
#   42 <last> <last> FF and the header record (50 polls, busy 40);
#   42 0000 last FF and the records (busy 40); the finalizer 55 ... (no 17,
#   no 65, no 80).
# Its verify mode is the CUW's: 3C, 76, then 17 over the records built from the
# BIN, as YotaFlash's throughput check sends it.
#
# Modes (param "mode"):
#   identify read each part's identity block (UDS 10 03, 23, 10 01) and log it
#            as "identity <part> <0x1000 block> <0x3082 field> mirrored". Only
#            "parts" and "<part>_size" are needed; nothing is armed.
#   verify   arm, log in, and have the part's loader compare the records with
#            its flash (17). Nothing is erased and nothing is committed. The
#            Engine first when both are selected; each completed compare ends
#            with an acknowledged 65. No prompt, erase, or application restart.
#   write    the update. flash_commit() comes just before the first erase.
#   recover  a part whose write was interrupted, with the same params. It asks
#            whether the ECM stayed powered: if it did, the logged-in loader is
#            reached with a status poll; if not, it logs in once to the loader
#            a blank application leaves running. Then erase, write and verify.
#   read     one part's whole flash, as YotaFlash reads it (10 03, 23 15 01
#            in 250-byte blocks, 10 01), into read_path on the SD card. It
#            logs "reading <part> into <read_path>" first, then "ids <part>
#            <22 F1 81 reply>" and, at the end, "read <part> <size> <s2 s1>":
#            Fletcher's sums over the bytes' 32-bit words (word_sum).
#            Without <part>_size the size is found as YotaFlash's read finds
#            it: the identity block at 0x1000 mirrored at one flash end.
#            Nothing is armed or committed: Stop ends it at once.
#
# Params (flat, as flash_param() reads them):
#   mode               "identify" | "verify" | "write" | "recover" | "read"
#   parts              "transmission", "engine" or "transmission,engine"
#                      (read: one of them)
#   read_path          read: the /sd/... file the image is written to (replaced)
#   gap_us             frame spacing on the loaders, 250..1000 (default 300)
#   <part>_records     /sd/... records file (format below)
#   <part>_size        flash size: 0x200000 or 0x180000 engine, 0x140000 TCM
#   <part>_installed   72 hex characters: the 36-byte identity block at 0x1000
#                      YotaFlash approved for this ECU (password, calibration)
#   <part>_aux         4 hex characters: the 0x3082 field (optional)
#   <part>_target      72 hex characters: the destination's identity block
#                      (optional): recover also accepts a loader naming it
#   recover_password   recover after a power cycle: "installed" (default) or
#                      "target", the one password its single login sends
#   dry_run_first     write mode: 1 compares ALL cores (engine first), retains
#                      the final loader, then asks dry-run-ready / write,cancel.
#                      Only write authorizes erase; CUW writing is TCM first.
#   preverify         write mode: 1 compares all records before each first erase
#   <part>_verify      verify mode: "match" (default) or "any" (a status 02
#                      mismatch still counts as a clean transport test)
#   detail_blocks      verify mode: 1 compares one native 4 KiB record at a
#                      time and logs compact blocktotal/blockdiff lines for
#                      the web UI; standalone dry run only, nothing is erased
#   <part>_kind        "cuw" (default) or "bin": a BIN write (one part only)
#   <part>_finalizer   a BIN: its 5-byte finalizer, 55 ..., in hex
#   <part>_memory      recover (optional): the interrupted write's 9-byte memory
#                      map, which the loader must report again
#   retries            write and recover: attempts after a failure (0..3,
#                      default 2). Before every record is written an attempt
#                      starts from the erase; after, it verifies again; a 02
#                      starts from the erase. The TCM's 65 is asked again on
#                      its own. outage_s: how long to wait for a loader that
#                      stopped answering (default 300)
#
# Records file ("YFR1", big-endian):
#   0   "YFR1"
#   4   u16 record count (flash size / 4096)
#   6   u16 flags: bit 0 = transformed ZV (OEM CUW records); bit 1 = a BIN's
#       header record comes first, ahead of the count's flash records
#   8   u32 total record bytes
#   12  u32 Adler-32 of the record bytes (YotaFlash's; the script does not
#       check it: YotaFlash reads each staged file back before the run)
#   16  u32 length of each record
#   ..  the records back to back, each one 4 KiB page as the loader takes it

import string
import gc

var PIECE = 1024          # the most a loader request carries
var APP_ID = 0x1C4        # the engine application's broadcast, every 24 ms
var APP_FRAMES = 3        # this many after the arm: the application still runs
var SEED_RETRIES = 10     # 7F 27 37 (power-up lockout) is asked again each second
var GC_RECORDS = 16       # an explicit collection every this many records (see stream)

# Requests and replies made once: the passes would otherwise leave a few bytes
# objects of garbage per piece (see stream).
var ACK = bytes('3C')
var POLL = bytes('50')

var MODULES = {
  'engine': {
    'diag': 0x700, 'tx': 0x001, 'rx': 0x002,
    'setup': bytes('200701000200'), 'kind': bytes('0700'),
    'sizes': [0x180000, 0x200000], 'prefix': '89663-', 'label': 'engine'
  },
  'transmission': {
    'diag': 0x701, 'tx': 0x003, 'rx': 0x004,
    'setup': bytes('200703000400'), 'kind': bytes('0100'),
    'sizes': [0x140000], 'prefix': '89665-', 'label': 'TCM'
  }
}

# ---- small helpers --------------------------------------------------------------

# The run's result keeps about 145 characters of an error and a log line 119,
# so the whole message goes to the log first.
def fail(msg)
  var i = 0
  while i < size(msg)
    flash_log((i == 0 ? 'error: ' : '  ') + msg[i .. i + 99])
    i += 100
  end
  raise 'toyota_error', msg
end

# A failure after the commit says what the operator does next, as a
# "next: <step> [<part>]" log line YotaFlash reads: recover (the part is
# half-written: keep the ECM powered), power-cycle (nothing on the ECU is
# half-written; then release the lock), check-tcm (the TCM is verified but
# its 65 was not acknowledged: power-cycle and check, never recover) or
# check-bin (a BIN's records are written but its finalizer was not
# acknowledged: power-cycle and read IDs; recover only if it does not boot).
def fail_next(step, part, msg)
  flash_log('next: ' + step + (part != nil ? ' ' + part['name'] : ''))
  fail(msg)
end

def hex(b)
  if b == nil return 'nothing' end
  return b.tohex()
end

def now_ms()
  return flash_micros() / 1000
end

def is_hex(s, n)
  if type(s) != 'string' || size(s) != n * 2 return false end
  for i: 0 .. size(s) - 1
    var c = string.byte(s[i])
    var digit = c >= 0x30 && c <= 0x39
    var upper = c >= 0x41 && c <= 0x46
    var lower = c >= 0x61 && c <= 0x66
    if !digit && !upper && !lower return false end
  end
  return true
end

def u16(v)
  var b = bytes()
  b.add(v & 0xFFFF, -2)
  return b
end

# bytes b without leading and trailing spaces and NULs
def trim(b)
  var lo = 0
  var hi = b.size() - 1
  while lo <= hi && (b[lo] == 0x20 || b[lo] == 0x00) lo += 1 end
  while hi >= lo && (b[hi] == 0x20 || b[hi] == 0x00) hi -= 1 end
  if hi < lo return bytes() end
  return b[lo .. hi]
end

# the calibration field of an identity block (bytes 12..28, spaces trimmed right)
def calibration(block)
  var f = block[12 .. 28]
  var hi = f.size() - 1
  while hi >= 0 && f[hi] == 0x20 hi -= 1 end
  if hi < 0 return '' end
  return f[0 .. hi].asstring()
end

def p_str(name, dflt)
  var v = flash_param(name)
  if v == nil
    if dflt == nil fail('missing param ' + name) end
    return dflt
  end
  if type(v) != 'string' fail(name + ' must be a string') end
  return v
end

def p_int(name, dflt, lo, hi)
  var v = flash_param(name)
  if v == nil
    if dflt == nil fail('missing param ' + name) end
    return dflt
  end
  if type(v) != 'int' || v < lo || v > hi
    fail(name + ' must be an integer ' + str(lo) + '..' + str(hi))
  end
  return v
end

def p_hex(name, n, required)
  var v = flash_param(name)
  if v == nil
    if required fail('missing param ' + name) end
    return nil
  end
  if !is_hex(v, n) fail(name + ' must be ' + str(n * 2) + ' hex characters') end
  return bytes(v)
end

# ---- diagnostics (ISO-TP on 0x700/0x708 and 0x701/0x709) ------------------------

# A request and its reply, as YotaFlash's diagnostic() takes them: the positive
# reply to the request's service (and sub-function for 10 and 27) is the answer,
# 7F for the service with any NRC but 78 is a refusal, anything else is skipped.
# 7F xx 78 (response pending) waits timeout again. Replies an earlier request
# left behind are dropped before sending; flow control that never comes is a
# timeout. Returns ['ok', reply], ['refused', reply] or ['timeout', nil].
def diag(h, req, timeout)
  while flash_recv(h, 0) != nil end
  try
    flash_send(h, req, timeout)
  except .. as e, m
    if e == 'flash_error' && m == 'ESP_ERR_TIMEOUT' return ['timeout', nil] end
    raise e, m
  end
  var until = now_ms() + timeout
  while true
    var left = until - now_ms()
    var r = left > 0 ? flash_recv(h, left) : nil
    if r == nil return ['timeout', nil] end
    var n = r.size()
    var echo = (req[0] != 0x10 && req[0] != 0x27) || (n >= 2 && r[1] == req[1])
    if n >= 1 && r[0] == req[0] + 0x40 && echo return ['ok', r] end
    if n >= 3 && r[0] == 0x7F && r[1] == req[0]
      if r[2] != 0x78 return ['refused', r] end
      until = now_ms() + timeout
    end
  end
end

def diag_ok(h, req, timeout, what)
  var r = diag(h, req, timeout)
  if r[0] == 'timeout' fail(what + ': no reply to ' + hex(req)) end
  if r[0] == 'refused' fail(what + ': ' + hex(req) + ' refused with ' + hex(r[1])) end
  return r[1]
end

# Only an explicit 23 NRC 11/31/33 allows stock metadata inference. A short
# reply, timeout, session error, or any live contradiction remains a refusal.
def memory_blocked(r)
  return r[0] == 'refused' && r[1].size() == 3 && r[1][0] == 0x7F &&
         r[1][1] == 0x23 && (r[1][2] == 0x11 || r[1][2] == 0x31 || r[1][2] == 0x33)
end

# A positive F181 response must name exactly one 12-character Toyota CID.
# Preserve the wire CID in the approval; native login uses the stock header's
# calibration string and still has to authenticate independently.
def installed_id(reply, part)
  var what = part['m']['label'] + ' installed calibration'
  if reply.size() < 17 || reply.size() > 20 || reply[0 .. 2] != bytes('62F181') || reply[3] != 1
    fail(what + ': expected one F181 calibration ID')
  end
  var cid = reply[4 .. 15].asstring()
  if cid[0 .. 4] != part['m']['prefix'][0 .. 4]
    fail(what + ': wrong module in F181')
  end
  for i: 0 .. 11
    var c = reply[i + 4]
    if !(c >= 0x30 && c <= 0x39) && !(c >= 0x41 && c <= 0x5A)
      fail(what + ': invalid F181 calibration ID')
    end
  end
  if cid[10 .. 11] != '00' fail(what + ': unsupported F181 revision suffix') end
  if reply.size() > 16
    for i: 16 .. reply.size() - 1
      if reply[i] != 0 fail(what + ': extra F181 data') end
    end
  end
  return cid
end

# Read the header, its mirror, and aux in order, retaining every live block
# even after a blocked read. The log reports indexed blocks separately to fit
# the device's bounded log lines; inferred metadata is never called live mirrored.
def read_identity(part, sessions)
  var m = part['m']
  var h = sessions[m['diag']]
  var what = m['label'] + ' identity'
  diag_ok(h, bytes('1003'), 2000, what)
  var blocks = []
  var blocked = 0
  for f: [[0x1000, 36], [part['size'] - 36, 36], [0x3082, 2]]
    var req = bytes('231501')
    req.add(f[0], -4)
    req.add(f[1], 1)
    var r = diag(h, req, 2000)
    if memory_blocked(r)
      if blocked == 0 blocked = r[1][2] end
      blocks.push(nil)
      continue
    end
    if r[0] == 'timeout' fail(what + ': no reply to ' + hex(req)) end
    if r[0] == 'refused' fail(what + ': ' + hex(req) + ' refused with ' + hex(r[1])) end
    if r[1].size() != f[1] + 1 fail(what + ': short read at ' + string.format('0x%06X', f[0])) end
    blocks.push(r[1][1 .. r[1].size() - 1])
  end
  diag_ok(h, bytes('1001'), 2000, what)
  var ids = nil
  if blocked != 0
    ids = diag_ok(h, bytes('22F181'), 2000, what)
    installed_id(ids, part)
  end
  return {'blocks': blocks, 'blocked': blocked, 'ids': ids}
end

def identify(part, sessions)
  var m = part['m']
  var what = m['label'] + ' identity'
  var read = read_identity(part, sessions)
  var blocks = read['blocks']
  var header = nil
  if read['blocked'] != 0
    if !part.find('stock_fallback', false)
      fail(what + ': metadata blocked; no approved stock CUW fallback')
    end
    var cid = installed_id(read['ids'], part)
    if cid != part['installed_id'] fail(what + ': live F181 changed since stock approval') end
    for i: 0 .. 2
      var expected = i == 2 ? part['aux'] : part['installed']
      if blocks[i] != nil && blocks[i] != expected
        fail(what + ': live metadata block ' + str(i) + ' contradicts approved stock CUW')
      end
    end
    header = part['installed']
    var cal = calibration(header)
    if string.tr(cal[0 .. 10], '-', '') + '00' != cid
      fail(what + ': approved stock metadata does not name the live F181 calibration')
    end
    flash_log(m['label'] + ': metadata inferred from approved stock CUW; live CID ' + cid)
  else
    header = blocks[0]
    if header != blocks[1] fail(what + ': the identity block at 0x1000 is not mirrored at the end of flash') end
    if header != part['installed']
      fail(what + ': the ECU holds ' + calibration(header) + ' (' + hex(header) +
           '), not the block this job was approved for')
    end
    if part['aux'] != nil && blocks[2] != part['aux']
      fail(what + ': the 0x3082 field is ' + hex(blocks[2]) + ', not ' + hex(part['aux']))
    end
  end
  var cal = calibration(header)
  if !string.startswith(cal, m['prefix']) fail(what + ': unexpected calibration ' + cal) end
  part['calibration'] = cal
  part['password'] = header[4 .. 7]
  flash_log(m['label'] + ' runs ' + cal)
end

# ---- the arm (cold boot only) ---------------------------------------------------

def seed(sessions, id, active)
  for attempt: 0 .. SEED_RETRIES
    var r = diag(sessions[id], bytes('2701'), 1500)
    if r[0] == 'ok' return r[1] end
    if r[0] == 'refused' && r[1][2] == 0x37 && attempt < SEED_RETRIES
      if attempt == 0
        flash_log(string.format('0x%03X: security delay after power-up (7F 27 37), asking again each second', id))
      end
      sleep_ms(1000)
      for c: active
        diag_ok(sessions[c], bytes('1002'), 1500, 'programming session')
      end
    elif r[0] == 'refused'
      fail(string.format('0x%03X refused the seed request: ', id) + hex(r[1]))
    else
      fail(string.format('0x%03X: no seed', id))
    end
  end
  fail(string.format('0x%03X kept its security delay', id))
end

# Counts the engine application's 0x1C4 broadcasts through window_ms.
def application_runs(window_ms)
  var until = now_ms() + window_ms
  var seen = 0
  while true
    var left = until - now_ms()
    if left <= 0 return false end
    var f = flash_can_recv(left, [APP_ID])
    if f == nil return false end
    seen += 1
    if seen >= APP_FRAMES return true end
  end
end

def drain_raw()
  while flash_can_recv(0) != nil end
end

# Legacy CUW central gateway: AE 5F, 16-byte AES seed/key, then 10 60.
# Kept in the job so the two-stage path never needs a PC callback.
def gateway_xtime(x)
  return ((x << 1) ^ ((x & 0x80) != 0 ? 0x11B : 0)) & 0xFF
end

def gateway_key(seed)
  if seed.size() != 16 fail('gateway seed must contain 16 bytes') end
  var box = bytes('637C777BF26B6FC53001672BFED7AB76CA82C97DFA5947F0ADD4A2AF9CA472C0B7FD9326363FF7CC34A5E5F171D8311504C723C31896059A071280E2EB27B27509832C1A1B6E5AA0523BD6B329E32F8453D100ED20FCB15B6ACBBE394A4C58CFD0EFAAFB434D338545F9027F503C9FA851A3408F929D38F5BCB6DA2110FFF3D2CD0C13EC5F974417C4A77E3D645D197360814FDC222A908846EEB814DE5E0BDBE0323A0A4906245CC2D3AC629195E479E7C8376D8DD54EA96C56F4EA657AAE08BA78252E1CA6B4C6E8DD741F4BBD8B8A703EB5664803F60E613557B986C11D9EE1F8981169D98E949B1E87E9CE5528DF8CA1890DBFE6426841992D0FB054BB16')
  var rk = bytes('83FA98419CDFD3C2021395B27259E507')
  var rc = 1
  while rk.size() < 176
    var n = rk.size()
    var t = rk[n-4 .. n-1]
    if n % 16 == 0
      var first = t[0]
      t[0] = box[t[1]] ^ rc
      t[1] = box[t[2]]
      t[2] = box[t[3]]
      t[3] = box[first]
      rc = gateway_xtime(rc)
    end
    for i: 0 .. 3 rk.add(rk[n-16+i] ^ t[i], 1) end
  end
  var s = seed[0 .. 15]
  for i: 0 .. 15 s[i] = s[i] ^ rk[i] end
  for round: 1 .. 10
    var t = bytes()
    for i: 0 .. 15 t.add(box[s[i]], 1) end
    for row: 0 .. 3
      for col: 0 .. 3 s[4*col+row] = t[4*((col+row)%4)+row] end
    end
    if round < 10
      for col: 0 .. 3
        var n = col*4
        var a=s[n] var b=s[n+1] var c=s[n+2] var d=s[n+3]
        var z=a^b^c^d
        s[n]   = a ^ z ^ gateway_xtime(a^b)
        s[n+1] = b ^ z ^ gateway_xtime(b^c)
        s[n+2] = c ^ z ^ gateway_xtime(c^d)
        s[n+3] = d ^ z ^ gateway_xtime(d^a)
      end
    end
    for i: 0 .. 15 s[i] = s[i] ^ rk[round*16+i] end
  end
  return s
end

def gateway_send(pci, data, address)
  if address==nil address=0x5F end
  var f=bytes() f.add(address,1) f=f+pci+data
  while f.size()<8 f.add(0xAA,1) end
  if !flash_can_send(0x750,f) fail('gateway CAN send failed') end
end

def gateway_frame(until, address)
  while now_ms()<until
    var f=flash_can_recv(until-now_ms(),[0x758])
    if f==nil return nil end
    var d=f[1]
    if d.size()==1 && d[0]==address fail('gateway response missing ISO-TP PCI') end
    if d.size()>=2 && d[0]==address return d[1 .. d.size()-1] end
  end
  return nil
end

def gateway_request(p, timeout, address, pending_ms)
  if address==nil address=0x5F end
  var pending_limit=nil
  var until=now_ms()+timeout
  if p.size()<=6
    var pci=bytes() pci.add(p.size(),1)
    gateway_send(pci,p,address)
  else
    var pci=bytes() pci.add(0x10 | (p.size()>>8),1) pci.add(p.size()&255,1)
    gateway_send(pci,p[0..4],address)
    var off=5 var seq=1 var block=0 var sent=0 var gap=1
    while off<p.size()
      if off==5 || (block>0 && sent==block)
        while true
          var fc=gateway_frame(until,address)
          if fc==nil fail('gateway key flow-control timeout') end
          if fc.size()<3 fail('short gateway flow control') end
          if fc[0]==0x31 continue end
          if fc[0]!=0x30 fail('gateway key flow control refused') end
          var st=fc[2]
          if st>0x7F && (st<0xF1 || st>0xF9) fail('invalid gateway STmin') end
          gap=st>=0xF1 ? 1 : (st==0 ? 1 : st)
          block=fc[1] sent=0
          break
        end
      end
      if now_ms()>=until fail('gateway key transmit timeout') end
      sleep_ms(gap)
      var stop=off+6 if stop>p.size() stop=p.size() end
      var pci=bytes() pci.add(0x20|seq,1)
      gateway_send(pci,p[off..stop-1],address)
      off=stop seq=(seq+1)&15 sent+=1
    end
  end
  var seen=false
  while true
    var d=gateway_frame(until,address)
    if d==nil
      if seen fail('gateway pending response timed out') end
      return ['timeout',nil]
    end
    seen=true
    var r=nil
    if d[0]>>4==0
      var n=d[0]
      if n<1 || n>6 || d.size()<n+1 fail('invalid gateway single frame') end
      r=d[1..n]
    elif d[0]>>4==1
      if d.size()!=7 fail('short gateway first frame') end
      var n=((d[0]&15)<<8)|d[1]
      if n<=6 || n>4095 fail('invalid gateway payload length') end
      r=d[2..6]
      var seq=1
      while r.size()<n
        gateway_send(bytes('300100'),bytes(),address)
        var cf=gateway_frame(until,address)
        if cf==nil fail('incomplete gateway response') end
        var count=n-r.size() if count>6 count=6 end
        if cf.size()<count+1 || cf[0]!=(0x20|seq) fail('out-of-sequence gateway frame') end
        r=r+cf[1..count] seq=(seq+1)&15
      end
    else
      fail('unexpected gateway PCI')
    end
    if r.size()==3 && r[0]==0x7F && r[1]==p[0]
      if r[2]==0x78
        if pending_ms!=nil && pending_ms>0
          if pending_limit==nil pending_limit=now_ms()+180000 end
          if now_ms()>=pending_limit fail('ignition response pending exceeded 180 seconds') end
          until=now_ms()+pending_ms
          if until>pending_limit until=pending_limit end
        end
        continue
      end
      return ['refused',r]
    end
    if r[0]!=p[0]+0x40 fail('unexpected gateway response') end
    return ['ok',r]
  end
end

def gateway_expect(p, expected, timeout, what)
  var r=gateway_request(p,timeout)
  if r[0]!='ok' || r[1]!=expected fail('gateway '+what+': '+r[0]+' '+hex(r[1])) end
end

# Cuw.exe:0056646C, selected 0P5-CAN86/87/89 profiles. Preserve the
# two setting bytes: A advertises support; bit 40 in B cancels auto IG-OFF.
def prepare_ignition()
  var r=gateway_request(bytes('1003'),1000,0xE9,5530)
  if r[0]=='timeout' return end
  if r[0]=='refused' && r[1]==bytes('7F1012')
    r=gateway_request(bytes('1070'),1000,0xE9,5000)
    if r[0]=='refused' && r[1][2]>=0x11 && r[1][2]<=0x13 return end
    if r[0]!='ok' || r[1]!=bytes('50') fail('E9 ignition fallback: '+r[0]+' '+hex(r[1])) end
  else
    if r[0]!='ok' || r[1].size()<6 || r[1][0..1]!=bytes('5003') fail('E9 ignition session: '+r[0]+' '+hex(r[1])) end
    r=gateway_request(bytes('222001'),1000,0xE9,5530)
    if r[0]!='ok' || r[1].size()<5 || r[1][0..2]!=bytes('622001') fail('E9 ignition settings: '+r[0]+' '+hex(r[1])) end
    if (r[1][3]&0x40)==0 return end
    var p=bytes('2E2001') p.add(r[1][3],1) p.add(r[1][4]|0x40,1)
    r=gateway_request(p,1000,0xE9,5530)
    if r[0]!='ok' || r[1]!=bytes('6E2001') fail('E9 ignition-off cancellation: '+r[0]+' '+hex(r[1])) end
  end
  flash_log('E9: automatic ignition-off cancellation acknowledged')
end

def prepare_gateway()
  var r=gateway_request(bytes('3E'),1000)
  if r[0]!='ok'
    var present=r[0]=='refused'
    r=gateway_request(bytes('3E00'),1000)
    if r[0]=='timeout' && !present return end
    if r[0]=='ok' && r[1]==bytes('7E00') fail('P5 gateway authentication is not supported; stopped before arming the ECM') end
    fail('gateway detection: '+r[0]+' '+hex(r[1]))
  end
  if r[1]!=bytes('7E') fail('unexpected legacy gateway response') end
  flash_log('gateway: authenticating the central gateway')
  r=gateway_request(bytes('2751'),5000)
  if r[0]!='ok' || r[1].size()!=18 || r[1][1]!=0x51 fail('gateway seed: '+r[0]+' '+hex(r[1])) end
  var key=gateway_key(r[1][2..17])
  sleep_ms(100)
  gateway_expect(bytes('2752')+key,bytes('675234'),5000,'key')
  sleep_ms(100)
  gateway_expect(bytes('1060'),bytes('50'),5000,'programming mode')
  sleep_ms(1500)
end

# Cold recovery may have a silent engine or TCM already in its native loader.
# Prepare the gateway and any healthy applications, as PCMFlash recovery does.
# Never use this on the still-powered path, which keeps its logged-in loader.
def prepare_loaders(sessions, programmed, recovery)
  flash_phase('arm')
  prepare_ignition()
  prepare_gateway()
  var active = []
  for id: [0x701, 0x700]
    var r = diag(sessions[id], bytes('1002'), 1500)
    if r[0] == 'ok'
      active.push(id)
    elif r[0] != 'timeout' || (!recovery && (id == 0x700 || programmed.find(id) != nil))
      fail(string.format('0x%03X did not open a programming session (', id) +
           (r[0] == 'refused' ? hex(r[1]) : 'no reply') + ')')
    end
  end
  for id: active
    var s = seed(sessions, id, active)
    if s.size() != 6 fail(string.format('0x%03X: unexpected seed ', id) + hex(s)) end
    sleep_ms(480)
    var key = bytes('2702')
    key.add(s[2], 1)
    key.add(s[3] ^ 0x60, 1)
    key.add(s[4] ^ 0x60, 1)
    key.add(s[5], 1)
    diag_ok(sessions[id], key, 1500, string.format('0x%03X security key', id))
  end
  for i: 0 .. 2
    flash_can_send(0x720, bytes('02A027AAAAAAAAAA'))
    sleep_ms(i == 2 ? 240 : 210)
  end
  for id: active
    # the application can halt before it answers
    var r = diag(sessions[id], bytes('31011003'), 300)
    if r[0] == 'refused' fail(string.format('0x%03X refused the arm: ', id) + hex(r[1])) end
    if id == active[active.size() - 1] drain_raw() end
    sleep_ms(40)
  end
  if application_runs(1200)
    fail('the engine application still runs after the arm: power the ECM off and on ' +
         '(a cold boot; an earlier unfinished session blocks the arm) and start again')
  end
  return active.size()
end

def arm(sessions, programmed)
  var count = prepare_loaders(sessions, programmed, false)
  flash_state('untouched')
  flash_log('armed: ' + str(count) + ' core(s) in their loaders')
end

# ---- the native loaders (0x001/0x002 engine, 0x003/0x004 TCM) -------------------

def drain(lh)
  while flash_recv(lh, 0) != nil end
end

def ack(lh, timeout, what)
  var r = flash_recv(lh, timeout)
  if r != ACK
    if r == nil fail(what + ': no acknowledgement from the loader') end
    fail(what + ': the loader answered ' + hex(r) + ', not 3C')
  end
end

def command(lh, req, timeout, what)
  flash_send(lh, req, timeout)
  ack(lh, timeout, what)
end

# Polls status (50) until the loader is done (00). busy is what it reports while
# still working: 40 after a written piece, 20 while comparing. 02 ends a compare
# that found a difference. Returns 'done' or 'mismatch'.
def status(lh, busy, what)
  var until = now_ms() + 30000
  while now_ms() < until
    command(lh, POLL, 2000, what)
    var s = flash_recv(lh, 2000)
    if s == nil fail(what + ': no status') end
    if s.size() != 1 fail(what + ': status ' + hex(s)) end
    var v = s[0]
    var mismatch = busy == 0x20 && v == 0x02
    if v != 0x00 && v != busy && !mismatch fail(what + ': loader status ' + hex(s)) end
    ack(lh, 2000, what)
    if v == 0x00 return 'done' end
    if mismatch return 'mismatch' end
    sleep_ms(20)
  end
  fail(what + ': the loader stayed busy')
end

def login(lh, m, password, allowed)
  for w: [bytes('00'), bytes('00'), m['setup'], m['kind'], password]
    flash_send(lh, w, 1000)
    sleep_ms(12)
  end
  ack(lh, 1000, m['label'] + ' loader login')
  var until = now_ms() + 1000
  while true
    var left = until - now_ms()
    var id = left > 0 ? flash_recv(lh, left) : nil
    if id == nil fail(m['label'] + ' loader: no identity after the login') end
    if id != ACK
      var name = trim(id).asstring()
      if allowed.find(name) != nil && (name != '' || id.size() == 16) return name end
      fail(m['label'] + ' loader identity ' + hex(id) + ' is not ' + allowed.concat(' or '))
    end
  end
end

# GetMemoryInfo (76): 3C, the 9-byte map, 3C. The map must cover the part's
# flash, and its encoding bit must suit the records.
def memory_info(lh, part, transformed)
  var what = part['m']['label'] + ' memory map'
  command(lh, bytes('76'), 1000, what)
  var info = flash_recv(lh, 1000)
  if info == nil fail(what + ': none') end
  var last = part['size'] - 1
  if info.size() != 9 || info[0] != 0 || info[1] != 0 || info[2] != 0 ||
     ((info[3] << 16) | (info[4] << 8) | info[5]) != last
    fail(what + ': ' + hex(info) + ' does not cover ' + string.format('0x%X bytes', part['size']))
  end
  ack(lh, 1000, what)
  if part.find('memory') != nil && info != part['memory']
    fail(what + ': ' + hex(info) + ' differs from the interrupted write\'s ' + hex(part['memory']))
  end
  var wants = (info[7] & 0x80) != 0
  if wants != transformed
    fail(what + ': the loader wants ' + (wants ? 'transformed' : 'plaintext') +
         ' records, the job holds the other kind')
  end
  flash_log(part['m']['label'] + ' memory map ' + hex(info))
  return info
end

# After the login: Toyota acknowledges the identity (3C), then reads the map.
# A BIN write asks as ProgramBIN does: 3C, 05 and 75, each answered or not.
def open_loader(lh, part, rec, allowed, bin_write)
  flash_phase(part['m']['label'] + ': login')
  var name = login(lh, part['m'], part['password'], allowed)
  if bin_write
    for c: ['3C', '05', '75']
      flash_send(lh, bytes(c), 1000)
      flash_recv(lh, 400)
      sleep_ms(10)
    end
  else
    flash_send(lh, bytes('3C'), 1000)
    flash_recv(lh, 400)
  end
  part['memory'] = memory_info(lh, part, rec['transformed'])
  return name
end

def range_of(rec)
  var r = bytes('0000') + u16(rec['count'] - 1)
  r.add(0xFF, 1)
  return r
end

# The detailed dry run uses one native 4 KiB record at a time. The loader's
# 0x17 range uses inclusive record numbers, so a one-record range is page..page.
def range_of_page(page)
  var r = u16(page) + u16(page)
  r.add(0xFF, 1)
  return r
end

# Streams every record in pieces of up to 1 KiB, polling status after each.
#
# Memory: every piece leaves its replies as garbage. Berry collects on its own
# only once its heap doubles, which the ~1.3 MB of engine records put past the
# WiCAN's PSRAM, so its collections would come from failed allocations, and
# those skip the destructors that free bytes buffers (be_gc.c): the buffers
# would leak until a real out-of-memory error, which no except catches. An
# explicit gc.collect() runs them, so the passes collect every GC_RECORDS records.
def stream(lh, part, rec, busy, pass)
  var label = part['m']['label']
  var what = label + ' ' + pass
  var quiet = pass == 'verify block'
  if !quiet flash_phase(label + ': ' + pass) end
  # progress in flash covered: each record is one 4 KiB page, however few
  # bytes its compressed form takes (an engine's 512 records are 1.25 MiB)
  var total = rec['count'] * 4096
  var i = 0
  var result = 'done'
  var t0 = now_ms()
  try
    for pieces: rec['pieces']
      var size = 0
      for p: pieces size += p.size() end
      var sent = 0
      for p: pieces
        command(lh, p, 5000, what)
        if status(lh, busy, what) == 'mismatch'
          if i != rec['count'] - 1 || sent + p.size() != size
            fail(what + ': early mismatch; comparison incomplete')
          end
          result = 'mismatch'
        end
        sent += p.size()
        flash_progress(i * 4096 + sent * 4096 / size, total)
        if result != 'done' break end
      end
      if result != 'done' break end
      i += 1
      if i % GC_RECORDS == 0 gc.collect() end
    end
  except .. as e, m
    raise e, str(m) + ' (record ' + str(i) + ')'
  end
  gc.collect()
  if !quiet
    if result == 'mismatch'
      flash_log(what + ': status 02 (a record differs) after record ' + str(i))
    else
      flash_log(what + ': ' + str(rec['count']) + ' records in ' + str((now_ms() - t0) / 1000) + ' s')
    end
  end
  return result
end

def compare(lh, part, rec)
  command(lh, bytes('17') + range_of(rec), 15000, part['m']['label'] + ' start verify')
  return stream(lh, part, rec, 0x20, 'verify')
end

def blockdiff_log(part, first, statuses)
  flash_log('blockdiff ' + part['name'] + ' ' + str(first) + ' ' + statuses.asstring())
end

# Detailed standalone verify: preserve a compact status map in the WiCAN log.
# It is intentionally not used by write preverify, which remains aggregate and
# fast. A transport exception leaves later records absent for the UI to mark
# unchecked rather than pretending they matched.
def compare_detailed(lh, part, rec)
  var label = part['m']['label']
  flash_phase(label + ': verify blocks')
  flash_log('blocktotal ' + part['name'] + ' ' + str(rec['count']))
  var statuses = bytes()
  var first = 0
  var result = 'done'
  for page: 0 .. rec['count'] - 1
    var one = {'pieces': [rec['pieces'][page]], 'count': 1}
    command(lh, bytes('17') + range_of_page(page), 15000, label + ' start verify block')
    var checked = stream(lh, part, one, 0x20, 'verify block')
    if checked == 'mismatch'
      statuses.add(0x44, 1) # D: different
      result = 'mismatch'
    else
      statuses.add(0x4D, 1) # M: match
    end
    if statuses.size() >= 24 || page == rec['count'] - 1
      blockdiff_log(part, first, statuses)
      first = page + 1
      statuses = bytes()
    end
  end
  return result
end

# Erase and write: one attempt.
def erase_and_write(lh, part, rec)
  var label = part['m']['label']
  flash_phase(label + ': erase')
  flash_state('loader')
  command(lh, bytes('42') + range_of(rec), 15000, label + ' erase')
  stream(lh, part, rec, 0x40, 'write')
end

# A BIN write's records, one attempt, as ProgramBIN: 05, the header record
# over the last page, then the flash records. The finalizer comes on its own
# (finalize_bin). part['erased'] notes that an erase went out.
#
# The header record holds the destination's password: YotaFlash logs in to a
# blank loader with the installed one while the header page is erased but not
# yet written, and with the destination's after. The log says which:
# "<label>: header page erased" and "<label>: header record written".
def bin_records(lh, part, rec)
  var label = part['m']['label']
  var last = u16(rec['count'] - 1)
  command(lh, bytes('05'), 5000, label + ' write mode (05)')
  flash_phase(label + ': header')
  flash_state('loader')
  var r = bytes('42') + last + last
  r.add(0xFF, 1)
  part['erased'] = true
  command(lh, r, 15000, label + ' header erase')
  flash_log(label + ': header page erased')
  stream(lh, part, {'pieces': [rec['header']], 'count': 1, 'bytes': rec['header_bytes']}, 0x40, 'header')
  flash_log(label + ': header record written')
  flash_phase(label + ': erase')
  command(lh, bytes('42') + range_of(rec), 15000, label + ' erase')
  stream(lh, part, rec, 0x40, 'write')
end

# The finalizer (55 ...), once every record is written. A lost answer is asked
# again on its own, as the TCM's 65: a written image is never erased again for
# it. If it stays unanswered, the loader may have finished and started the
# application, so the next step is a power cycle and a look, not a recovery.
def finalize_bin(lh, part)
  var label = part['m']['label']
  flash_phase(label + ': finalize')
  var what = label + ' finalizer (' + hex(part['finalizer']) + ')'
  var last = ''
  for attempt: 0 .. 2
    try
      if attempt > 0
        sleep_ms(500)
        drain(lh)
      end
      command(lh, part['finalizer'], 15000, what)
      return
    except .. as e, m
      if e != 'flash_error' && e != 'toyota_error' raise e, m end
      last = str(m)
      flash_log(what + ' attempt ' + str(attempt + 1) + ': ' + last)
    end
  end
  flash_state('unknown')
  fail_next('check-bin', part, 'every ' + label + ' record was written, but the finalizer was not ' +
            'acknowledged (' + last + '). Do not recover now: power-cycle the ECM and read its IDs. ' +
            'If the application runs, release the lock; if it does not boot, recover')
end

# A loader keeps its state while the ECM stays powered. After a failure, poll
# status (50) until it answers, so the part can be written again from the erase.
def wait_for_loader(lh, part, outage_ms)
  var label = part['m']['label']
  flash_phase(label + ': waiting for the loader (keep the ECM powered)')
  flash_log(label + ': waiting up to ' + str(outage_ms / 1000) +
            ' s for the loader; do NOT power-cycle the ECM')
  var until = now_ms() + outage_ms
  while now_ms() < until
    sleep_ms(500)
    drain(lh)
    try
      flash_send(lh, bytes('50'), 1000)
      if flash_recv(lh, 1000) == bytes('3C')
        var s = flash_recv(lh, 1000)
        var a = flash_recv(lh, 1000)
        if s != nil && s.size() == 1 && a == bytes('3C') &&
           (s[0] == 0x00 || s[0] == 0x02)
          flash_log(label + ': the loader answers again (status ' + hex(s) + ')')
          return
        end
      end
    except 'flash_error' as e, m
      # the bus or the flow control is still down: keep waiting
    end
  end
  fail_next('recover', part, label + ': the loader stopped answering. Keep the ECM powered and run ' +
            'this job with mode "recover"; a power cycle now may leave it unrecoverable over CAN')
end

# The TCM's end of programming (65), asked again on its own if unanswered.
def end_tcm(lh)
  var done = false
  var last = ''
  for attempt: 0 .. 2
    if !done
      try
        if attempt > 0
          sleep_ms(500)
          drain(lh)
        end
        command(lh, bytes('65'), 5000, 'TCM end of programming (65)')
        done = true
      except .. as e, m
        if e != 'flash_error' && e != 'toyota_error' raise e, m end
        last = str(m)
        flash_log('TCM 65 attempt ' + str(attempt + 1) + ': ' + last)
      end
    end
  end
  if !done
    flash_state('unknown')
    fail_next('check-tcm', nil, 'the TCM is written and verified, but its end of programming (65) was ' +
              'not acknowledged (' + last + '). Do not run recover: power-cycle the ECM and check ' +
              'that the TCM answers')
  end
end

# One part. A failure before the write pass ends starts again from the erase.
# Once every record is written, a failure in the verify pass only runs the
# verify again; a verify that finds a difference (02) starts again from the
# erase. The TCM's 65 comes after, on its own: a verified image is never erased
# again for a missing acknowledgement.
def program(lh, part, rec, retries, outage_ms)
  var label = part['m']['label']
  var attempt = 0
  var written = false
  var verified = false
  if part['kind'] == 'bin'
    # A BIN has no verify pass: the finalizer ends it. A failure while the
    # records go starts again from 05 (an assumption, as the CUW's restart:
    # VirtualProgram.Restartable); a failure before any erase ends the run.
    while !written
      try
        bin_records(lh, part, rec)
        written = true
      except .. as e, m
        if e != 'flash_error' && e != 'toyota_error' && e != 'nrc' raise e, m end
        flash_log(label + ' attempt ' + str(attempt + 1) + ' failed: ' + str(m))
        if !part.find('erased', false)
          fail_next('power-cycle', nil, label + ': ' + str(m) + ' before any erase: nothing was written. ' +
                    'Power-cycle the ECM')
        end
        if attempt >= retries
          fail_next('recover', part, label + ' write failed after ' + str(attempt + 1) +
                    ' attempt(s): ' + str(m) + '. Keep the ECM powered and run mode "recover"')
        end
        attempt += 1
        wait_for_loader(lh, part, outage_ms)
      end
    end
    finalize_bin(lh, part)
    flash_log(label + ': written and finalized')
    return
  end
  while !verified
    try
      if !written
        erase_and_write(lh, part, rec)
        written = true
      end
      if compare(lh, part, rec) == 'done'
        verified = true
      else
        written = false
        fail(label + ': the loader found a written record unlike the job (status 02)')
      end
    except .. as e, m
      if e != 'flash_error' && e != 'toyota_error' && e != 'nrc' raise e, m end
      flash_log(label + ' attempt ' + str(attempt + 1) + ' failed: ' + str(m))
      if attempt >= retries
        fail_next('recover', part, label + ' write failed after ' + str(attempt + 1) +
                  ' attempt(s): ' + str(m) + '. Keep the ECM powered and run mode "recover"')
      end
      attempt += 1
      wait_for_loader(lh, part, outage_ms)
      if written flash_log(label + ': every record was written; verifying again') end
    end
  end
  flash_log(label + ': written and verified')
  if part['name'] == 'transmission' end_tcm(lh) end
end

def end_reprogramming()
  flash_phase('end')
  flash_can_send(0x720, bytes('0180AAAAAAAAAAAA'))
  sleep_ms(200)
end

# ---- the job's data -------------------------------------------------------------

def part_of(name, mode)
  var m = MODULES.find(name)
  if m == nil fail('unknown part "' + name + '" (transmission or engine)') end
  var part = {'name': name, 'm': m, 'kind': 'cuw'}
  # a read without a size finds it (0)
  part['size'] = p_int(name + '_size', mode == 'read' ? 0 : nil, 0, 0x200000)
  if m['sizes'].find(part['size']) == nil && !(mode == 'read' && part['size'] == 0)
    fail(name + '_size ' + string.format('0x%X', part['size']) + ' is not a ' + m['label'] + ' flash size')
  end
  if mode == 'identify' || mode == 'read' return part end
  part['path'] = p_str(name + '_records', nil)
  part['installed'] = p_hex(name + '_installed', 36, true)
  part['aux'] = p_hex(name + '_aux', 2, false)
  part['stock_fallback'] = p_int(name + '_stock_fallback', 0, 0, 1) == 1
  if part['stock_fallback']
    part['installed_id'] = p_str(name + '_installed_id', nil)
    if size(part['installed_id']) != 12 fail(name + '_installed_id must have 12 characters') end
  end
  part['verify'] = p_str(name + '_verify', 'match')
  if part['verify'] != 'match' && part['verify'] != 'any'
    fail(name + '_verify must be "match" or "any"')
  end
  part['memory'] = p_hex(name + '_memory', 9, false)   # recover: the interrupted write's map
  part['kind'] = p_str(name + '_kind', 'cuw')
  if part['kind'] == 'bin'
    part['finalizer'] = p_hex(name + '_finalizer', 5, true)
    if part['finalizer'][0] != 0x55 fail(name + '_finalizer must start with 55') end
    if p_hex(name + '_target', 36, false) == nil fail(name + ': a BIN needs ' + name + '_target') end
  elif part['kind'] != 'cuw'
    fail(name + '_kind must be "cuw" or "bin"')
  end
  return part
end


# The part's records, read into memory, so the SD card is not read while a
# core is being written.
def load(part)
  var path = part['path']
  var label = part['m']['label']
  flash_phase(label + ': load records')
  var head = flash_file_read(path, 0, 16)
  if head == nil || head.size() != 16 || head[0 .. 3].asstring() != 'YFR1'
    fail(path + ' is not a YFR1 records file')
  end
  var count = head.get(4, -2)
  var flags = head.get(6, -2)
  var total = head.get(8, -4) & 0xFFFFFFFF   # get() of 4 bytes is signed
  if count != part['size'] / 4096 fail(path + ': ' + str(count) + ' records for ' + str(part['size'] / 4096) + ' pages') end
  var has_header = (flags & 2) != 0
  if has_header != (part['kind'] == 'bin')
    fail(path + (has_header ? ': a BIN\'s records, for a CUW part' : ': no header record, for a BIN part'))
  end
  var n_all = count + (has_header ? 1 : 0)
  var lens = flash_file_read(path, 16, 4 * n_all)
  if lens == nil || lens.size() != 4 * n_all fail(path + ': short index') end
  var off = 16 + 4 * n_all
  if flash_file_size(path) != off + total fail(path + ': its size does not match its index') end
  var sum = 0
  var records = []
  for i: 0 .. n_all - 1
    var n = lens.get(4 * i, -4) & 0xFFFFFFFF
    if n < 1 || n > 8192 fail(path + ': record ' + str(i) + ' is ' + str(n) + ' bytes') end
    var pieces = []
    var k = 0
    while k < n
      var c = n - k < PIECE ? n - k : PIECE
      var b = flash_file_read(path, off + k, c)
      if b == nil || b.size() != c fail(path + ': read error at ' + str(off + k)) end
      pieces.push(b)
      k += c
    end
    records.push(pieces)
    off += n
    sum += n
  end
  if sum != total fail(path + ': its records do not add up to its index') end
  flash_log(label + ': ' + str(count) + ' records, ' + str(total) + ' bytes' + (has_header ? ' with the header record' : ''))
  var rec = {'pieces': records, 'count': count, 'bytes': total, 'transformed': (flags & 1) == 1}
  if has_header
    var header = records[0]
    records.remove(0)
    var hb = 0
    for p: header hb += p.size() end
    rec['header'] = header
    rec['header_bytes'] = hb
    rec['bytes'] = total - hb
  end
  return rec
end

# Recovery of one interrupted part, with the job's own params and records.
def recover(part, sessions, loaders, retries, outage_ms)
  var m = part['m']
  var lh = loaders[part['name']]
  var rec = load(part)
  part['calibration'] = calibration(part['installed'])
  # a loader after an interrupted update may name the destination (or nothing)
  var allowed = [part['calibration'], '']
  var target = p_hex(part['name'] + '_target', 36, false)
  if target != nil && allowed.find(calibration(target)) == nil allowed.push(calibration(target)) end
  # One login per cold boot: which password a blank loader takes after an
  # interrupted update is not known, so the operator picks one per attempt
  # (recover_password: installed, the default, or target).
  var which = p_str('recover_password', 'installed')
  if which == 'installed'
    part['password'] = part['installed'][4 .. 7]
  elif which == 'target' && target != nil
    part['password'] = target[4 .. 7]
  else
    fail('recover_password must be installed, or target with ' + part['name'] + '_target')
  end
  var answer = flash_ask('Has the ECM been powered off since the ' + m['label'] + ' write stopped?',
                         'still-powered,power-cycled')
  flash_phase(m['label'] + ': find the loader')
  if answer == 'still-powered'
    # the loader that took the interrupted write is still logged in
    wait_for_loader(lh, part, 10000)
  elif answer == 'power-cycled'
    # a blank or half-written application: listen first, then one login
    if part['name'] == 'engine'
      if application_runs(8000) fail('the engine application runs: nothing to recover, run mode "write"') end
      # Broadcast filtering must not turn a healthy app into a blank-app guess.
      var r = diag(sessions[m['diag']], bytes('1001'), 500)
      if r[0] != 'timeout' fail('the engine application answers: nothing to recover, run mode "write"') end
    else
      # as YotaFlash's applicationBoots: ask for 8 s; any answer is the application
      var until = now_ms() + 8000
      while now_ms() < until
        var r = diag(sessions[m['diag']], bytes('1001'), 500)
        if r[0] != 'timeout' fail('the TCM application answers: nothing to recover, run mode "write"') end
      end
    end
    var count = prepare_loaders(sessions, [], true)
    flash_log('recovery: prepared gateway and ' + str(count) + ' responding core(s)')
    open_loader(lh, part, rec, allowed, part['kind'] == 'bin')
  else
    fail('unexpected answer ' + str(answer))
  end
  flash_commit(m['label'] + ' recovery')
  program(lh, part, rec, retries, outage_ms)
  flash_state('untouched')   # nothing half-written: the part holds its new image
  if part['kind'] != 'bin' end_reprogramming() end
  if flash_abort_requested()
    flash_log('Stop came after the recovery had started: the part was written and verified')
  end
  flash_log('done: ' + m['label'] + ' recovered. Power-cycle the ECM to start it')
  return m['label'] + ' recovered'
end

# ---- a read (mode "read") -------------------------------------------------------

var READ_BLOCK = 250      # bytes per 23 15 01 request, as YotaFlash reads
var READ_FLUSH = 16000    # bytes held before each append to the SD file
var READ_TRIES = 6        # attempts per block, as YotaFlash's DumpModule
var READ_SIZES = [0x140000, 0x180000, 0x200000]
var read_retries = 0      # blocks asked again in this read

# One block of flash, as YotaFlash's DumpModule asks for it: a timeout or a
# reply of the wrong length is asked again, up to READ_TRIES attempts. 7F 23
# 7F (the ECU dropped back to its default session) enters 10 03 again first.
# 7F 23 31 is nil when past_end is true (a size probe beyond the flash); any
# other refusal fails the read. A 23 reply carries no address, so a block that
# needed another attempt after a timeout waits 250 ms: a late reply to the
# first attempt arrives then, and the next request's flush drops it.
def read_block(h, off, n, what, past_end)
  var req = bytes('231501')
  req.add(off, -4)
  req.add(n, 1)
  var last = 'no reply'
  var timed_out = false
  var attempt = 0
  while attempt < READ_TRIES
    attempt += 1
    if attempt > 1 read_retries += 1 end
    var r = diag(h, req, 2000)
    if r[0] == 'ok'
      if r[1].size() == n + 1
        if timed_out sleep_ms(250) end
        return r[1]
      end
      last = 'a reply of ' + str(r[1].size() - 1) + ' bytes'
    elif r[0] == 'refused'
      var nrc = r[1][2]
      if nrc == 0x31 && past_end return nil end
      if nrc != 0x7F
        fail(what + ': the read at ' + string.format('0x%06X', off) + ' was refused with ' + hex(r[1]))
      end
      last = 'the ECU left its extended session'
      flash_log(what + ': ' + last + ' at ' + string.format('0x%06X', off) + '; entering it again')
      diag(h, bytes('1003'), 2000)
    else
      last = 'no reply'
      timed_out = true
    end
  end
  fail(what + ': the read at ' + string.format('0x%06X', off) + ' failed ' + str(READ_TRIES) +
       ' times (' + last + ')')
end

# The flash size, as YotaFlash's DetectModuleSize finds it: the identity block
# at 0x1000 mirrored at exactly one Gen-2 flash end.
def detect_size(h, what)
  var ref = read_block(h, 0x1000, 36, what, false)[1 .. 36]
  var cal = calibration(ref)
  if !string.startswith(cal, '89663-') && !string.startswith(cal, '89665-')
    fail(what + ': no recognizable identity block at 0x1000 (' + hex(ref) + '): give its size')
  end
  var found = 0
  for flash_end: READ_SIZES
    var r = read_block(h, flash_end - 36, 36, what, true)
    if r != nil && r[1 .. 36] == ref
      if found != 0 fail(what + ': the identity block is mirrored at two flash ends: give its size') end
      found = flash_end
    end
  end
  if found == 0 fail(what + ': the identity block at 0x1000 is mirrored at no flash end: give its size') end
  return found
end

# Fletcher's two sums over the image's 32-bit little-endian words (a short
# tail padded with zeros), both mod 2^32: s1 += word, s2 += s1. YotaFlash sums
# the downloaded file the same way, so a match covers the ECU's bytes through
# this script, the SD card and the download. sums is [s1, s2].
def word_sum(b, sums)
  var s1 = sums[0]
  var s2 = sums[1]
  var n = b.size()
  var i = 0
  while i + 4 <= n
    s1 = (s1 + b.get(i, 4)) & 0xFFFFFFFF   # get() of 4 bytes is signed
    s2 = (s2 + s1) & 0xFFFFFFFF
    i += 4
  end
  if i < n
    var t = b[i .. n - 1]
    while t.size() < 4 t.add(0, 1) end
    s1 = (s1 + t.get(0, 4)) & 0xFFFFFFFF
    s2 = (s2 + s1) & 0xFFFFFFFF
  end
  return [s1, s2]
end

# The part's whole flash into path, appended READ_FLUSH bytes at a time so a
# 2 MiB image never sits in memory.
def read_flash(part, sessions, path)
  var m = part['m']
  var h = sessions[m['diag']]
  var what = m['label'] + ' read'
  if !string.startswith(path, '/sd/') || string.find(path, '..') >= 0 || size(path) >= 128 ||
     string.find(path, ' ') >= 0
    fail('read_path must be a short path under /sd/, without spaces')
  end
  # the run's first line: YotaFlash finds the file from it when it takes over a read
  flash_log('reading ' + part['name'] + ' into ' + path)
  flash_phase(what)
  diag_ok(h, bytes('1003'), 2000, what)
  var total = part['size']
  if total == 0
    total = detect_size(h, what)
    flash_log(what + ': flash size ' + string.format('0x%X', total))
  end
  var ids = diag(h, bytes('22F181'), 2000)
  if ids[0] == 'ok'
    var b = ids[1]
    if b.size() > 50 b = b[0 .. 49] end
    flash_log('ids ' + part['name'] + ' ' + b.tohex())
  end
  var buf = bytes(READ_FLUSH + READ_BLOCK)
  var sums = [0, 0]
  var off = 0
  var first = true
  var began = now_ms()
  read_retries = 0
  flash_progress(0, total)
  while off < total
    var n = total - off < READ_BLOCK ? total - off : READ_BLOCK
    var r = read_block(h, off, n, what, false)
    buf .. r[1 .. n]
    off += n
    if buf.size() >= READ_FLUSH || off == total
      sums = word_sum(buf, sums)
      flash_file_write(path, buf, !first)
      first = false
      buf.clear()
      gc.collect()
    end
    if off % (READ_BLOCK * 8) == 0 || off == total flash_progress(off, total) end
  end
  diag(h, bytes('1001'), 2000)
  var took = (now_ms() - began) / 1000
  if flash_file_size(path) != total fail(path + ': the file is not ' + str(total) + ' bytes') end
  flash_log(what + ': ' + str(total) + ' bytes in ' + str(took) + ' s' +
            (read_retries > 0 ? ', ' + str(read_retries) + ' blocks asked again' : ''))
  flash_log('read ' + part['name'] + ' ' + str(total) + ' ' + string.format('%08x%08x', sums[1], sums[0]))
  return m['label'] + ' read: ' + str(total) + ' bytes'
end

# Close comparisons before switching cores. For dry-run-first retain the final
# login and loaded records through confirmation; it is the first write target.
# Standalone verify closes every core. No erase precedes the answer.
def compare_all(parts, loaders, rec, allow_mismatch, detail)
  var results = []
  for i: 0 .. parts.size() - 1
    var part = parts[i]
    var lh = loaders[part['name']]
    var label = part['m']['label']
    if i > 0 rec = load(part) end
    open_loader(lh, part, rec, [part['calibration']], false)
    var r = detail ? compare_detailed(lh, part, rec) : compare(lh, part, rec)
    if !allow_mismatch || i < parts.size() - 1
      flash_phase(label + ': close dry loader')
      command(lh, bytes('65'), 5000, label + ' dry-run close (65)')
      flash_log(label + ': dry-run 65 acknowledged')
      sleep_ms(500)
    else
      flash_log(label + ': holding loader open for write confirmation')
    end
    # Release the pieces themselves, including references in saved tracebacks.
    if !allow_mismatch || i < parts.size() - 1
      rec['pieces'].clear()
      if rec.find('header') != nil rec['header'].clear() end
      rec = nil
      gc.collect()
    end
    if r == 'mismatch' && !allow_mismatch && part['verify'] == 'match'
      fail(label + ': the ECU\'s flash differs from these records (status 02)')
    end
    results.push(label + (r == 'done' ? ' matches' : ' differs (02)'))
  end
  flash_log('verify done: ' + results.concat(', ') + '. Nothing was erased')
  return {'results': results, 'retained': rec}
end

# ---- the job --------------------------------------------------------------------

def run()
  var mode = p_str('mode', nil)
  if mode != 'identify' && mode != 'verify' && mode != 'write' && mode != 'recover' && mode != 'read'
    fail('mode must be identify, verify, write, recover or read')
  end
  var gap = p_int('gap_us', 300, 250, 1000)
  var retries = p_int('retries', 2, 0, 3)
  var outage_ms = p_int('outage_s', 300, 10, 1800) * 1000
  var parts = []
  for name: string.split(p_str('parts', nil), ',')
    var n = string.tr(name, ' ', '')
    for q: parts
      if q['name'] == n fail('part ' + n + ' is listed twice') end
    end
    parts.push(part_of(n, mode))
  end
  if parts.size() == 0 fail('no parts') end
  if parts.size() == 2 && parts[0]['name'] != 'transmission'
    fail('Toyota\'s order is the transmission, then the engine')
  end
  if mode == 'recover' && parts.size() != 1 fail('recover one part at a time') end
  if mode == 'read' && parts.size() != 1 fail('read one part at a time') end
  var dry_first = mode == 'write' && p_int('dry_run_first', 0, 0, 1) == 1
  var detail_blocks = mode == 'verify' && p_int('detail_blocks', 0, 0, 1) == 1
  var read_path = mode == 'read' ? p_str('read_path', nil) : nil
  for part: parts
    if part['kind'] == 'bin' && parts.size() != 1 fail('a BIN programs one core: a job of its own') end
  end
  if mode != 'recover'
    # a recover run starts under the failed write's lock: can_start() refuses
    # then (the bus stays up). The ECU state is left alone: a held lock's is
    # the failed write's, an idle one's the run's start set to untouched.
    if !can_start() fail('the WiCAN\'s CAN bus did not start') end
  end

  # the diagnostic sessions and each part's loader session
  var sessions = {}
  for id: [0x700, 0x701]
    sessions[id] = flash_isotp(id, id + 8, {'pad': 0xAA})
  end
  if mode == 'identify'
    # what YotaFlash's gates judge before it approves a job; nothing is armed
    flash_phase('identify')
    var found = []
    for part: parts
      var read = read_identity(part, sessions)
      var b = read['blocks']
      if read['blocked'] != 0
        # Each line stays below the device's 119-character log limit. The
        # presence bitmask detects lost/truncated partial evidence, including
        # readable footer/aux blocks after an earlier denied read.
        var mask = 0
        for i: 0 .. 2
          if b[i] != nil
            mask = mask | (1 << i)
            flash_log('identity-partial ' + part['name'] + ' ' + str(i) + ' ' + hex(b[i]))
          end
        end
        flash_log('identity-blocked ' + part['name'] + ' ' + string.format('%02X', read['blocked']) +
                  ' ' + hex(read['ids']) + ' ' + str(mask))
        found.push(part['m']['label'] + ' metadata blocked')
      else
        flash_log('identity ' + part['name'] + ' ' + hex(b[0]) + ' ' + hex(b[2]) + ' ' +
                  (b[0] == b[1] ? 'mirrored' : 'unmirrored'))
        found.push(part['m']['label'] + ' ' + calibration(b[0]))
      end
    end
    return found.concat(', ')
  end
  if mode == 'read' return read_flash(parts[0], sessions, read_path) end
  var loaders = {}
  var programmed = []
  for part: parts
    var m = part['m']
    loaders[part['name']] = flash_isotp(m['tx'], m['rx'], {'pad': 0xAA, 'gap_us': gap})
    programmed.push(m['diag'])
  end

  if mode == 'recover' return recover(parts[0], sessions, loaders, retries, outage_ms) end

  # A separate list keeps Toyota's TCM-first write order unchanged.
  var dry_parts = []
  for name: ['engine', 'transmission']
    for part: parts
      if part['name'] == name dry_parts.push(part) end
    end
  end
  var do_compare = mode == 'verify' || dry_first
  var retained = false
  var rec = load(do_compare ? dry_parts[0] : parts[0])
  flash_phase('identify')
  for part: parts identify(part, sessions) end
  arm(sessions, programmed)
  if do_compare
    var checked = compare_all(dry_parts, loaders, rec, dry_first, detail_blocks)
    rec = checked['retained']
    gc.collect()
    if mode == 'verify' return checked['results'].concat(', ') end
    if dry_parts[dry_parts.size() - 1]['name'] != parts[0]['name']
      fail('retained loader differs from first write target')
    end
    flash_phase('dry-run-ready')
    # Keep this run and its native transport handles alive. No commit or erase
    # precedes the answer; a disconnected host cannot authorize the write.
    var answer = flash_ask('dry-run-ready', 'write,cancel')
    if answer != 'write'
      flash_phase('dry-run-cancelled')
      flash_log('Dry run complete; writing declined; nothing erased')
      return 'Dry run complete; writing declined; nothing erased'
    end
    # Reuse both the final native session and its already-validated records.
    # No SD reload, 65, CheckID, or new gateway setup after confirmation.
    retained = true
  end

  var committed = false
  var results = []
  for i: 0 .. parts.size() - 1
    var part = parts[i]
    var lh = loaders[part['name']]
    var label = part['m']['label']
    if i > 0
      if committed && flash_abort_requested()
        fail_next('power-cycle', nil, 'stopped after the ' + parts[i - 1]['m']['label'] + ' part; the ' +
                  label + ' was not touched. Power-cycle the ECM')
      end
      # the last for loop's iterator stays reachable from Berry's saved
      # traceback, so empty the list itself before letting it go
      rec['pieces'].clear()
      rec = nil
      gc.collect()
      try
        rec = load(part)
      except .. as e, m
        var msg = str(m) + '. The ' + label + ' was not touched' +
                  (committed ? '; the ' + parts[i - 1]['m']['label'] + ' part is done' : '')
        if committed fail_next('power-cycle', nil, msg) end
        fail(msg)
      end
      sleep_ms(500)   # Toyota's tool logged in to the engine after the TCM's 65
    end
    if committed && flash_abort_requested()
      fail_next('power-cycle', nil, 'stopped after the ' + parts[i - 1]['m']['label'] + ' part; the ' +
                label + ' was not touched. Power-cycle the ECM')
    end
    if !retained || i > 0
      open_loader(lh, part, rec, [part['calibration']], mode == 'write' && part['kind'] == 'bin')
    end
    if !dry_first && p_int('preverify', 0, 0, 1) == 1
      command(lh, bytes('17') + range_of(rec), 15000, label + ' start pre-write verify')
      var checked = stream(lh, part, rec, 0x20, 'preverify')
      flash_log(label + ': transfer verified before erase; target ' +
                (checked == 'mismatch' ? 'differs (02), continuing' : 'matches'))
    end
    if !committed
      flash_commit(label + ' erase')
      committed = true
    elif flash_abort_requested()
      fail_next('power-cycle', nil, 'stopped after the ' + parts[i - 1]['m']['label'] + ' part; the ' +
                label + ' was not touched. Power-cycle the ECM')
    end
    program(lh, part, rec, retries, outage_ms)
    flash_state('untouched')   # nothing half-written: the part holds its new image
    results.push(label + ' written')
  end
  if parts[0]['kind'] != 'bin' end_reprogramming() end
  if flash_abort_requested()
    flash_log('Stop came after the last part had started: every part was written and verified')
  end
  flash_log('done: ' + results.concat(', ') + '. Power-cycle the ECM to start it')
  return results.concat(', ')
end

return run()

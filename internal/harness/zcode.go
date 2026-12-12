package harness

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/SuperMarioYL/harness-canary/internal/scan"
)

// ZCode is the ZCode adapter.
//
//   - Instruction files: AGENTS.md at the repo root plus the .zcode/AGENTS.md
//     convention (missing candidates simply show up as "missing" in the
//     dry-run plan).
//   - Headless probe: `zcode -p <prompt>` with the working directory set to
//     the repo root. ZCode desktop installs have no zcode CLI on PATH —
//     Detect reports that as a first-class outcome and the probe is skipped.
//   - Transcripts: main-session replies live in the SQLite database at
//     ~/.zcode/cli/db/db.sqlite (tables session/message/part; reply text sits
//     in part.data JSON). ZCode's only JSONL — subagent transcripts
//     (~/.zcode/cli/agents/sess_*/agent_*/transcript.jsonl) and model-io
//     dumps (~/.zcode/cli/rollout/model-io-*.jsonl) — is fallback only.
//
// The SQLite side uses the embedded read-only reader below (no driver, no
// subprocess): it walks the part table's b-tree newest rows first, overlays
// committed WAL frames, and stops as soon as every marker has been recalled.
type ZCode struct {
	root string
}

// NewZCode returns the ZCode adapter for a run rooted at root.
func NewZCode(root string) *ZCode { return &ZCode{root: root} }

func (z *ZCode) Name() string  { return "zcode" }
func (z *ZCode) Title() string { return "ZCode" }

// Detect reports ready when the zcode CLI is on PATH, cli-absent when only
// the ~/.zcode desktop-install directory exists, absent otherwise.
func (z *ZCode) Detect() Install { return detectInstall("zcode", ".zcode") }

func (z *ZCode) ConfigPaths() []string { return []string{"AGENTS.md", ".zcode/AGENTS.md"} }

func (z *ZCode) RunProbe(task ProbeTask) (ProbeResult, error) {
	args := []string{"-p", task.Prompt}
	out, duration, err := runProbeCmd("zcode", args, z.root, ProbeTimeout)
	return ProbeResult{
		Harness:  z.Name(),
		CLIBin:   "zcode",
		Args:     args,
		Dir:      z.root,
		Output:   out,
		Duration: duration,
	}, err
}

// ParseTranscript checks marker recall over the ZCode main-session SQLite
// store; the subagent/model-io JSONL files are fallback sources used only
// when the SQLite store is unavailable or unreadable.
func (z *ZCode) ParseTranscript(markers []string, since time.Time) (Recall, error) {
	rec := Recall{Complete: true}
	if len(markers) == 0 {
		return rec, nil
	}
	home, err := userHomeDir()
	if err != nil {
		return rec, fmt.Errorf("locate zcode transcript store: %w", err)
	}

	dbPath := filepath.Join(home, ".zcode", "cli", "db", "db.sqlite")
	evidence, err := scanSQLiteForMarkers(dbPath, markers, since)
	if err == nil {
		rec.Evidence = evidence
		rec.Sources = []string{dbPath}
		return rec, nil
	}
	rec.Notes = append(rec.Notes, fmt.Sprintf("sqlite store unavailable: %v", err))

	// Fallback sources only (plan §4): subagent transcripts and model-io dumps.
	agentsDir := filepath.Join(home, ".zcode", "cli", "agents")
	rolloutDir := filepath.Join(home, ".zcode", "cli", "rollout")
	agents, notes, okAgents := recentJSONLFiles(
		agentsDir, since,
		func(d fs.DirEntry) bool { return d.Name() == "transcript.jsonl" })
	rec.Notes = append(rec.Notes, notes...)
	rollout, notes, okRollout := recentJSONLFiles(
		rolloutDir, since,
		func(d fs.DirEntry) bool {
			return strings.HasPrefix(d.Name(), "model-io-") && strings.HasSuffix(d.Name(), ".jsonl")
		})
	rec.Notes = append(rec.Notes, notes...)

	files := append(agents, rollout...)
	// A missing fallback directory is benign — the sibling source may still
	// prove every marker — but a present yet unreadable one is not: a readable
	// sibling must not mask its read error. scanJSONLFiles may clear Complete
	// further for per-file read errors.
	rec.Complete = len(files) > 0 &&
		(!pathExists(agentsDir) || okAgents) &&
		(!pathExists(rolloutDir) || okRollout)
	scanJSONLFiles(&rec, files, markers)
	return rec, nil
}

var _ Adapter = (*ZCode)(nil)

// pathExists reports whether p exists. Any error other than "not exist" is
// treated as present, so an unreadable source can never be mistaken for an
// absent one.
func pathExists(p string) bool {
	_, err := os.Stat(p)
	return !errors.Is(err, fs.ErrNotExist)
}

// ---------------------------------------------------------------------------
// Minimal read-only SQLite reader.
//
// Enough of the SQLite file format (https://www.sqlite.org/fileformat2.html)
// to grep marker ids out of one table's newest rows without a driver or a
// subprocess: file header, table b-tree leaf/interior pages, record headers
// with varint serial types, overflow-page chains, and a committed-WAL overlay
// (with frame checksum verification) so rows still sitting in the -wal file
// are seen. Everything is bounds-checked; any structural surprise is an error
// that callers degrade on, never a panic.
// ---------------------------------------------------------------------------

const (
	// zcodeSQLiteLeafWindow bounds the newest-part scan: at most this many
	// leaf pages of the part table (plus their overflow chains) are read,
	// newest first. Fresh markers can only exist among the newest rows, so
	// the window both bounds cost on multi-gigabyte stores and stays
	// correct.
	zcodeSQLiteLeafWindow = 512

	sqlitePageInteriorTable = 0x05
	sqlitePageLeafTable     = 0x0d
)

type sqliteDB struct {
	f        *os.File
	fileSize int64
	pageSize uint32
	usable   uint32 // pageSize minus reserved bytes per page
	encoding uint32 // 1 = UTF-8, 2 = UTF-16le, 3 = UTF-16be

	walFile   *os.File
	walFrames map[uint32]int64 // page number -> frame data offset (committed frames, last wins)
}

// openSQLite opens a SQLite database file read-only and loads its committed
// WAL overlay. A missing file surfaces as an fs.ErrNotExist-wrapped error.
func openSQLite(path string) (*sqliteDB, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	hdr := make([]byte, 100)
	if _, err := io.ReadFull(f, hdr); err != nil {
		f.Close()
		return nil, fmt.Errorf("%s: too small to be a SQLite database", path)
	}
	if string(hdr[:16]) != "SQLite format 3\x00" {
		f.Close()
		return nil, fmt.Errorf("%s: not a SQLite 3 database", path)
	}
	pageSize := int(binary.BigEndian.Uint16(hdr[16:18]))
	if pageSize == 1 {
		pageSize = 65536
	}
	if pageSize < 512 || pageSize&(pageSize-1) != 0 {
		f.Close()
		return nil, fmt.Errorf("%s: invalid page size %d", path, pageSize)
	}
	db := &sqliteDB{
		f:        f,
		fileSize: info.Size(),
		pageSize: uint32(pageSize),
		usable:   uint32(pageSize) - uint32(hdr[20]),
		encoding: binary.BigEndian.Uint32(hdr[56:60]),
	}
	if db.usable < 480 { // per format spec: minimum usable size
		f.Close()
		return nil, fmt.Errorf("%s: invalid reserved-space byte", path)
	}
	db.loadWAL(path + "-wal")
	return db, nil
}

func (db *sqliteDB) Close() {
	db.f.Close()
	if db.walFile != nil {
		db.walFile.Close()
	}
}

// loadWAL maps committed frames of path-wal onto page numbers. Frames are
// valid only when their salts match the WAL header and their cumulative
// checksums verify; frames after the last commit are uncommitted and ignored.
// Any structural surprise just leaves the overlay empty — the main file is
// still scanned.
func (db *sqliteDB) loadWAL(walPath string) {
	wal, err := os.Open(walPath)
	if err != nil {
		return
	}
	var hdr [32]byte
	if _, err := io.ReadFull(wal, hdr[:]); err != nil {
		wal.Close()
		return
	}
	magic := binary.BigEndian.Uint32(hdr[0:4])
	if magic != 0x377f0682 && magic != 0x377f0683 {
		wal.Close()
		return
	}
	bigEndian := magic == 0x377f0683
	if binary.BigEndian.Uint32(hdr[8:12]) != db.pageSize {
		wal.Close()
		return
	}
	salt := hdr[16:24]
	s0 := binary.BigEndian.Uint32(hdr[24:28])
	s1 := binary.BigEndian.Uint32(hdr[28:32])

	info, err := wal.Stat()
	if err != nil {
		wal.Close()
		return
	}
	frameSize := int64(24 + db.pageSize)
	frames := (info.Size() - 32) / frameSize

	pending := make(map[uint32]int64)
	committed := make(map[uint32]int64)
	frame := make([]byte, frameSize)
	for i := int64(0); i < frames; i++ {
		off := 32 + i*frameSize
		if _, err := wal.ReadAt(frame, off); err != nil {
			break
		}
		if string(frame[8:16]) != string(salt) {
			break
		}
		page := frame[24:]
		n0, n1 := walChecksum(bigEndian, s0, s1, frame[0:8])
		n0, n1 = walChecksum(bigEndian, n0, n1, page)
		if n0 != binary.BigEndian.Uint32(frame[16:20]) || n1 != binary.BigEndian.Uint32(frame[20:24]) {
			break
		}
		s0, s1 = n0, n1
		pending[binary.BigEndian.Uint32(frame[0:4])] = off + 24
		if binary.BigEndian.Uint32(frame[4:8]) != 0 { // commit frame
			for pgno, dataOff := range pending {
				committed[pgno] = dataOff
			}
			pending = make(map[uint32]int64)
		}
	}
	if len(committed) > 0 {
		db.walFile = wal
		db.walFrames = committed
		return
	}
	wal.Close()
}

// walChecksum is SQLite's frame checksum: two 32-bit accumulators over 8-byte
// words, word order chosen by the WAL magic's low bit.
func walChecksum(bigEndian bool, s0, s1 uint32, b []byte) (uint32, uint32) {
	for i := 0; i+8 <= len(b); i += 8 {
		var w0, w1 uint32
		if bigEndian {
			w0 = binary.BigEndian.Uint32(b[i:])
			w1 = binary.BigEndian.Uint32(b[i+4:])
		} else {
			w0 = binary.LittleEndian.Uint32(b[i:])
			w1 = binary.LittleEndian.Uint32(b[i+4:])
		}
		s0 += w0 + s1
		s1 += w1 + s0
	}
	return s0, s1
}

// page returns the contents of page n (1-based), preferring the WAL overlay.
func (db *sqliteDB) page(n uint32) ([]byte, error) {
	if n == 0 {
		return nil, errors.New("sqlite: page number 0")
	}
	if off, ok := db.walFrames[n]; ok {
		buf := make([]byte, db.pageSize)
		if _, err := db.walFile.ReadAt(buf, off); err != nil {
			return nil, fmt.Errorf("sqlite: read wal page %d: %w", n, err)
		}
		return buf, nil
	}
	lo := int64(n-1) * int64(db.pageSize)
	if lo+int64(db.pageSize) > db.fileSize {
		return nil, fmt.Errorf("sqlite: page %d beyond end of file", n)
	}
	buf := make([]byte, db.pageSize)
	if _, err := db.f.ReadAt(buf, lo); err != nil {
		return nil, fmt.Errorf("sqlite: read page %d: %w", n, err)
	}
	return buf, nil
}

// pageHeaderOffset is 100 on page 1 (which also carries the file header).
func (db *sqliteDB) pageHeaderOffset(n uint32) int {
	if n == 1 {
		return 100
	}
	return 0
}

// sqliteValue is one decoded record value.
type sqliteValue struct {
	kind byte // 'n' null, 'i' integer, 't' text, 'b' blob, 'f' float
	i    int64
	text []byte
}

// scanTableRows walks the table b-tree rooted at root and calls visit for
// each row in DESCENDING rowid order (newest first for append-only tables)
// until visit returns false. maxLeaves bounds the number of leaf pages
// decoded (0 = all); when bounded, only the newest leaves are decoded.
func (db *sqliteDB) scanTableRows(root uint32, maxLeaves int, visit func(rowid int64, vals []sqliteValue) bool) error {
	leaves, err := db.tableLeaves(root)
	if err != nil {
		return err
	}
	if maxLeaves > 0 && len(leaves) > maxLeaves {
		leaves = leaves[len(leaves)-maxLeaves:]
	}
	for i := len(leaves) - 1; i >= 0; i-- {
		stop, err := db.scanLeafRows(leaves[i], visit)
		if err != nil || stop {
			return err
		}
	}
	return nil
}

// tableLeaves returns the leaf page numbers of a table b-tree in ascending
// rowid order, walking interior pages only. Cycles are guarded; a page whose
// type is not a table page aborts the scan (callers degrade, never guess).
// On multi-gigabyte stores this enumeration is the fixed cost of the scan
// (interior pages only); decoding is bounded by maxLeaves.
func (db *sqliteDB) tableLeaves(root uint32) ([]uint32, error) {
	var leaves []uint32
	seen := make(map[uint32]bool)
	var walk func(pgno uint32) error
	walk = func(pgno uint32) error {
		if seen[pgno] {
			return nil
		}
		seen[pgno] = true
		pg, err := db.page(pgno)
		if err != nil {
			return err
		}
		hdr := db.pageHeaderOffset(pgno)
		if len(pg) < hdr+8 {
			return fmt.Errorf("sqlite: page %d truncated", pgno)
		}
		switch pg[hdr] {
		case sqlitePageLeafTable:
			leaves = append(leaves, pgno)
		case sqlitePageInteriorTable:
			if len(pg) < hdr+12 {
				return fmt.Errorf("sqlite: page %d truncated header", pgno)
			}
			nCells := int(binary.BigEndian.Uint16(pg[hdr+3 : hdr+5]))
			cells := hdr + 12
			for i := 0; i < nCells; i++ {
				p := cells + 2*i
				if p+2 > len(pg) {
					return fmt.Errorf("sqlite: page %d cell array truncated", pgno)
				}
				off := int(binary.BigEndian.Uint16(pg[p : p+2]))
				if off+4 > len(pg) {
					return fmt.Errorf("sqlite: page %d cell out of range", pgno)
				}
				if err := walk(binary.BigEndian.Uint32(pg[off : off+4])); err != nil {
					return err
				}
			}
			return walk(binary.BigEndian.Uint32(pg[hdr+8 : hdr+12]))
		default:
			return fmt.Errorf("sqlite: page %d: unexpected page type %#x (WITHOUT ROWID tables are not supported)", pgno, pg[hdr])
		}
		return nil
	}
	if err := walk(root); err != nil {
		return nil, err
	}
	return leaves, nil
}

// scanLeafRows decodes the rows of one leaf table page in descending rowid
// order (the cell pointer array is ascending rowid). It returns true when
// visit asked to stop.
func (db *sqliteDB) scanLeafRows(pgno uint32, visit func(rowid int64, vals []sqliteValue) bool) (bool, error) {
	pg, err := db.page(pgno)
	if err != nil {
		return false, err
	}
	hdr := db.pageHeaderOffset(pgno)
	if len(pg) < hdr+8 {
		return false, fmt.Errorf("sqlite: page %d truncated", pgno)
	}
	nCells := int(binary.BigEndian.Uint16(pg[hdr+3 : hdr+5]))
	cells := hdr + 8
	for i := nCells - 1; i >= 0; i-- {
		p := cells + 2*i
		if p+2 > len(pg) {
			return false, fmt.Errorf("sqlite: page %d cell array truncated", pgno)
		}
		off := int(binary.BigEndian.Uint16(pg[p : p+2]))
		rowid, vals, err := db.leafCell(pg, off)
		if err != nil {
			return false, fmt.Errorf("sqlite: page %d cell %d: %w", pgno, i, err)
		}
		if !visit(rowid, vals) {
			return true, nil
		}
	}
	return false, nil
}

// leafCell decodes one leaf-table cell: varint payload length, varint rowid,
// payload — following the overflow chain when the payload spills.
func (db *sqliteDB) leafCell(pg []byte, off int) (int64, []sqliteValue, error) {
	payloadLen, n, err := getVarint(pg, off)
	if err != nil {
		return 0, nil, err
	}
	off += n
	rowid, n, err := getVarint(pg, off)
	if err != nil {
		return 0, nil, err
	}
	off += n
	payload, err := db.cellPayload(pg, off, payloadLen)
	if err != nil {
		return 0, nil, err
	}
	vals, err := db.decodeRecord(payload)
	if err != nil {
		return 0, nil, err
	}
	return int64(rowid), vals, nil
}

// cellPayload assembles a cell payload, following the overflow chain when
// the payload does not fit locally.
func (db *sqliteDB) cellPayload(pg []byte, off int, payloadLen uint64) ([]byte, error) {
	if payloadLen == 0 {
		return nil, nil
	}
	if uint64(db.fileSize) > 0 && payloadLen > uint64(db.fileSize) {
		return nil, fmt.Errorf("sqlite: implausible payload length %d", payloadLen)
	}
	local := localPayloadSize(int(payloadLen), int(db.usable))
	if local >= int(payloadLen) {
		if off+int(payloadLen) > len(pg) {
			return nil, errors.New("sqlite: local payload out of range")
		}
		return pg[off : off+int(payloadLen)], nil
	}
	if off+local+4 > len(pg) {
		return nil, errors.New("sqlite: overflow cell out of range")
	}
	out := make([]byte, 0, int(payloadLen))
	out = append(out, pg[off:off+local]...)
	next := binary.BigEndian.Uint32(pg[off+local : off+local+4])
	remaining := int(payloadLen) - local
	chunkSize := int(db.usable) - 4
	maxChain := int(payloadLen)/chunkSize + 2
	for chain := 0; remaining > 0; chain++ {
		if chain > maxChain {
			return nil, errors.New("sqlite: overflow chain too long")
		}
		if next == 0 {
			return nil, errors.New("sqlite: overflow chain truncated")
		}
		opg, err := db.page(next)
		if err != nil {
			return nil, err
		}
		next = binary.BigEndian.Uint32(opg[0:4])
		chunk := remaining
		if chunk > chunkSize {
			chunk = chunkSize
		}
		if 4+chunk > len(opg) {
			return nil, errors.New("sqlite: overflow page truncated")
		}
		out = append(out, opg[4:4+chunk]...)
		remaining -= chunk
	}
	return out, nil
}

// localPayloadSize returns how many payload bytes are stored in the cell for
// a table b-tree leaf (fileformat2.html §B-tree Pages).
func localPayloadSize(payloadLen, usable int) int {
	maxLocal := usable - 35
	minLocal := (usable-12)*32/255 - 23
	if payloadLen <= maxLocal {
		return payloadLen
	}
	k := minLocal + (payloadLen-minLocal)%(usable-4)
	if k <= maxLocal {
		return k
	}
	return minLocal
}

// decodeRecord decodes a SQLite record (header of serial types + values).
// Only null, integer, text, and blob values appear in the stores this tool
// reads; floats are tolerated and skipped.
func (db *sqliteDB) decodeRecord(payload []byte) ([]sqliteValue, error) {
	if len(payload) == 0 {
		return nil, nil
	}
	hdrLen, n, err := getVarint(payload, 0)
	if err != nil {
		return nil, err
	}
	if hdrLen < uint64(n) || hdrLen > uint64(len(payload)) {
		return nil, errors.New("sqlite: record header out of range")
	}
	var serials []uint64
	for pos := n; pos < int(hdrLen); {
		st, sn, err := getVarint(payload, pos)
		if err != nil {
			return nil, err
		}
		serials = append(serials, st)
		pos += sn
	}

	var vals []sqliteValue
	body := int(hdrLen)
	for _, st := range serials {
		size, kind := serialSize(st)
		if kind == 0 {
			return nil, fmt.Errorf("sqlite: reserved serial type %d", st)
		}
		if body+size > len(payload) {
			return nil, errors.New("sqlite: record body out of range")
		}
		raw := payload[body : body+size]
		body += size
		switch kind {
		case 'n':
			vals = append(vals, sqliteValue{kind: 'n'})
		case 'i':
			// Serial types 8 and 9 encode the constants 0 and 1 in the
			// type itself; other integers are big-endian signed bytes.
			i := decodeSQLiteInt(raw)
			if st == 9 {
				i = 1
			}
			vals = append(vals, sqliteValue{kind: 'i', i: i})
		case 'f':
			vals = append(vals, sqliteValue{kind: 'f'})
		case 't':
			vals = append(vals, sqliteValue{kind: 't', text: db.decodeText(raw)})
		case 'b':
			vals = append(vals, sqliteValue{kind: 'b', text: append([]byte(nil), raw...)})
		}
	}
	return vals, nil
}

// serialSize maps a serial type to (byte size, value kind). Kind 0 marks the
// reserved types 10 and 11.
func serialSize(st uint64) (int, byte) {
	switch {
	case st == 0:
		return 0, 'n'
	case st >= 1 && st <= 6:
		return [...]int{1, 2, 3, 4, 6, 8}[st-1], 'i'
	case st == 7:
		return 8, 'f'
	case st == 8:
		return 0, 'i'
	case st == 9:
		return 0, 'i'
	case st >= 12 && st%2 == 0:
		return int((st - 12) / 2), 'b'
	case st >= 13:
		return int((st - 13) / 2), 't'
	default:
		return 0, 0
	}
}

// decodeSQLiteInt decodes a big-endian signed integer of 1..8 bytes.
func decodeSQLiteInt(b []byte) int64 {
	if len(b) == 0 {
		return 0
	}
	var v uint64
	for _, c := range b {
		v = v<<8 | uint64(c)
	}
	// Sign-extend from the width of b.
	shift := uint(64 - 8*len(b))
	return int64(v<<shift) >> shift
}

// decodeText converts raw TEXT bytes to UTF-8 for matching (SQLite may store
// UTF-16 text when the database encoding says so).
func (db *sqliteDB) decodeText(raw []byte) []byte {
	switch db.encoding {
	case 2, 3:
		if len(raw)%2 != 0 {
			return raw
		}
		units := make([]uint16, len(raw)/2)
		for i := range units {
			if db.encoding == 3 {
				units[i] = binary.BigEndian.Uint16(raw[i*2:])
			} else {
				units[i] = binary.LittleEndian.Uint16(raw[i*2:])
			}
		}
		return []byte(string(utf16.Decode(units)))
	default:
		return raw
	}
}

// getVarint decodes a SQLite variable-length integer (1-9 bytes,
// big-endian 7-bit groups, 9th byte carries 8 bits).
func getVarint(b []byte, off int) (uint64, int, error) {
	var v uint64
	for i := 0; i < 8; i++ {
		if off+i >= len(b) {
			return 0, 0, errors.New("sqlite: varint out of range")
		}
		c := b[off+i]
		v = v<<7 | uint64(c&0x7f)
		if c&0x80 == 0 {
			return v, i + 1, nil
		}
	}
	if off+8 >= len(b) {
		return 0, 0, errors.New("sqlite: varint out of range")
	}
	v = v<<8 | uint64(b[off+8])
	return v, 9, nil
}

// ---------------------------------------------------------------------------
// part-table marker scan
// ---------------------------------------------------------------------------

// scanSQLiteForMarkers greps the newest rows of the `part` table for the
// given markers, newest first, stopping when every marker has been recalled,
// when rows older than since have been reached (the time_created column, if
// present, bounds the walk), or after zcodeSQLiteLeafWindow leaf pages.
// Evidence references cite the row: "<db>#part/<rowid>".
func scanSQLiteForMarkers(dbPath string, markers []string, since time.Time) ([]scan.Evidence, error) {
	db, err := openSQLite(dbPath)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	root, sql, err := db.tableRoot("part")
	if err != nil {
		return nil, err
	}
	timeCol := -1
	for i, col := range parseCreateColumns(sql) {
		if col == "time_created" {
			timeCol = i
			break
		}
	}

	var evidence []scan.Evidence
	remaining := make(map[string]bool, len(markers))
	for _, m := range markers {
		if scan.ValidMarker(m) {
			remaining[m] = true
		}
	}
	if len(remaining) == 0 {
		return nil, nil
	}
	oldest := int64(0)
	if !since.IsZero() {
		oldest = since.Unix() - 60 // one minute of slack for clock/mtime granularity
	}

	err = db.scanTableRows(root, zcodeSQLiteLeafWindow, func(rowid int64, vals []sqliteValue) bool {
		for _, v := range vals {
			if v.kind != 't' && v.kind != 'b' {
				continue
			}
			text := string(v.text)
			for _, m := range markers {
				if remaining[m] && strings.Contains(text, m) {
					evidence = append(evidence, scan.Evidence{
						Marker: m,
						Ref:    fmt.Sprintf("%s#part/%d", dbPath, rowid),
					})
					delete(remaining, m)
				}
			}
		}
		if len(remaining) == 0 {
			return false // every marker recalled
		}
		if timeCol >= 0 && timeCol < len(vals) && vals[timeCol].kind == 'i' {
			if ts := normalizeSQLiteTime(vals[timeCol].i); ts != 0 && ts < oldest {
				return false // reached rows older than this run
			}
		}
		return true
	})
	if err != nil {
		return evidence, err
	}
	return evidence, nil
}

// normalizeSQLiteTime converts an epoch value in seconds, milliseconds, or
// microseconds to seconds; 0 means "not a usable timestamp".
func normalizeSQLiteTime(v int64) int64 {
	switch {
	case v <= 0:
		return 0
	case v > 1e15:
		return v / 1e6
	case v > 1e12:
		return v / 1e3
	case v > 1e9: // plausible epoch seconds (2001+)
		return v
	default:
		return 0
	}
}

// tableRoot finds a named table in sqlite_master (root page 1) and returns
// its root page and CREATE TABLE SQL.
func (db *sqliteDB) tableRoot(name string) (uint32, string, error) {
	var root uint32
	var createSQL string
	err := db.scanTableRows(1, 0, func(_ int64, vals []sqliteValue) bool {
		if len(vals) < 5 || vals[0].kind != 't' || string(vals[0].text) != "table" {
			return true
		}
		if vals[1].kind == 't' && string(vals[1].text) == name && vals[3].kind == 'i' {
			root = uint32(vals[3].i)
			if vals[4].kind == 't' {
				createSQL = string(vals[4].text)
			}
			return false
		}
		return true
	})
	if err != nil {
		return 0, "", fmt.Errorf("sqlite: scan schema: %w", err)
	}
	if root == 0 {
		return 0, "", fmt.Errorf("sqlite: table %q not found", name)
	}
	return root, createSQL, nil
}

// parseCreateColumns extracts the column names from a CREATE TABLE statement
// (best effort: quoted identifiers containing commas, comments, and exotic
// syntax may defeat it; callers treat a miss as "no column" and fall back to
// the page window). Table-level constraints are skipped.
func parseCreateColumns(sql string) []string {
	open := strings.IndexByte(sql, '(')
	if open < 0 {
		return nil
	}
	body := sql[open+1:]
	if last := strings.LastIndexByte(body, ')'); last >= 0 {
		body = body[:last]
	}
	var cols []string
	depth := 0
	start := 0
	flush := func(field string) {
		name := firstIdentifier(field)
		if name == "" {
			return
		}
		switch strings.ToUpper(name) {
		case "PRIMARY", "UNIQUE", "CHECK", "FOREIGN", "CONSTRAINT":
			return // table-level constraint, not a column
		}
		cols = append(cols, name)
	}
	for i := 0; i < len(body); i++ {
		switch body[i] {
		case '(', '[':
			depth++
		case ')', ']':
			depth--
		case ',':
			if depth == 0 {
				flush(body[start:i])
				start = i + 1
			}
		}
	}
	flush(body[start:])
	return cols
}

// firstIdentifier returns the first bare or quoted identifier in a column
// definition ("data text not null" → "data").
func firstIdentifier(field string) string {
	field = strings.TrimLeft(field, " \t\r\n")
	if field == "" {
		return ""
	}
	if q := field[0]; q == '"' || q == '`' || q == '[' {
		closing := byte('"')
		if q == '[' {
			closing = ']'
		}
		end := strings.IndexByte(field[1:], closing)
		if end < 0 {
			return ""
		}
		return field[1 : 1+end]
	}
	end := 0
	for end < len(field) {
		c := field[end]
		if c == ' ' || c == '\t' || c == '\n' || c == '\r' {
			break
		}
		end++
	}
	return field[:end]
}

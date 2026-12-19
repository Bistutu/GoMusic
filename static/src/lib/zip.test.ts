import { describe, expect, it } from "vitest";
import { buildZip, crc32, sanitizeArchiveName } from "./zip";

describe("zip", () => {
  it("computes standard IEEE CRC-32", () => {
    const bytes = new TextEncoder().encode("123456789");
    expect(crc32(bytes)).toBe(0xcbf43926);
  });

  it("builds a valid STORE ZIP with UTF-8 filenames and exact contents", () => {
    const entries = [
      { name: "歌单-01（1-2）.txt", content: "晴天 - 周杰伦\n七里香 - 周杰伦" },
      { name: "歌单-02（3-3）.txt", content: "稻香 - 周杰伦" },
    ];
    const bytes = buildZip(entries, new Date(2026, 11, 19, 10, 48, 0));
    const view = new DataView(bytes.buffer);
    const decoder = new TextDecoder();

    // Check first local file header signature & UTF-8 flag.
    expect(view.getUint32(0, true)).toBe(0x04034b50);
    expect(view.getUint16(6, true)).toBe(0x0800);
    expect(view.getUint16(8, true)).toBe(0);

    // Walk local entries and verify exact names & payloads.
    let cursor = 0;
    const parsed: Array<{ name: string; content: string }> = [];
    for (let i = 0; i < entries.length; i++) {
      expect(view.getUint32(cursor, true)).toBe(0x04034b50);
      const nameLen = view.getUint16(cursor + 26, true);
      const dataLen = view.getUint32(cursor + 18, true);
      const nameStart = cursor + 30;
      const dataStart = nameStart + nameLen;
      const name = decoder.decode(bytes.subarray(nameStart, dataStart));
      const content = decoder.decode(
        bytes.subarray(dataStart, dataStart + dataLen),
      );
      parsed.push({ name, content });
      cursor = dataStart + dataLen;
    }
    expect(parsed).toEqual(entries);

    // Verify central directory signature and EOCD record count.
    expect(view.getUint32(cursor, true)).toBe(0x02014b50);
    const eocdOffset = bytes.length - 22;
    expect(view.getUint32(eocdOffset, true)).toBe(0x06054b50);
    expect(view.getUint16(eocdOffset + 10, true)).toBe(entries.length);
  });

  it("sanitizes unsafe archive filenames", () => {
    expect(sanitizeArchiveName('a/b\\c:d*e?"f<g>h|i')).toBe(
      "a_b_c_d_e__f_g_h_i",
    );
    expect(sanitizeArchiveName("   ")).toBe("GoMusic");
  });
});

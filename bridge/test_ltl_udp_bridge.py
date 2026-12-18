from ltl_udp_bridge import image_for, line_protocol, parse_datagram, reply


def test_full_datagram():
    assert parse_datagram(b"101;21.43;45.2;712;380;1;-67") == [
        ("sensor/temp/101", "21.43"), ("sensor/hum/101", "45.2"), ("sensor/volt/101", "712"),
        ("sensor/awake/101", "380"), ("sensor/pinned/101", "1"), ("sensor/rssi/101", "-67"),
    ]


def test_datagram_with_access_point():
    assert parse_datagram(b"253;21.43;45.2;712;1260;2;-78;f09fc2a1b2c3;11")[-3:] == [
        ("sensor/rssi/253", "-78"), ("sensor/bssid/253", "F0:9F:C2:A1:B2:C3"), ("sensor/channel/253", "11"),
    ]


def test_datagram_without_rssi_from_older_firmware():
    topics = [t for t, _ in parse_datagram(b"101;21.43;45.2;712;380;1")]
    assert topics[-1] == "sensor/pinned/101" and "sensor/rssi/101" not in topics


def test_sensor_read_failed_skips_temp_and_hum():
    topics = [t for t, _ in parse_datagram(b"7;;;690;1200;0")]
    assert topics == ["sensor/volt/007", "sensor/awake/007", "sensor/pinned/007"]


def test_malformed_datagrams_rejected():
    for bad in (b"", b"101;21.4;45;712;380", b"0;1;1;700;1;1", b"255;1;1;700;1;1", b"101;1;1;700;1;1;7",
                b"101;1;1;700;1;1;-67;9", b"101;1;1;700;1;1;-67;F09FC2A1B2;6", b"101;1;1;700;1;1;-67;F09FC2A1B2XX;6",
                b"101;1;1;700;1;1;-67;F09FC2A1B2C3;0", b"101;1;1;700;1;1;-67;F09FC2A1B2C3;6;1;1",
                b"101;x;45;712;380;1", b"101;21;45;2000;380;1", b"101;21;45;712;380;3", b"\xff\xfe"):
        assert parse_datagram(bad) is None, bad


def test_line_protocol_for_influxdb():
    assert line_protocol(parse_datagram(b"101;21.43;45.2;712;380;1;-67")) == \
        "ltl,room=101 temp=21.43,hum=45.2,volt=712i,awake=380i,pinned=1i,rssi=-67i"
    assert line_protocol(parse_datagram(b"7;;;690;1200;0")) == "ltl,room=007 volt=690i,awake=1200i,pinned=0i"
    assert line_protocol(parse_datagram(b"101;21.43;45.2;712;380;1;-67;F09FC2A1B2C3;6")) == \
        'ltl,room=101 temp=21.43,hum=45.2,volt=712i,awake=380i,pinned=1i,rssi=-67i,bssid="F0:9F:C2:A1:B2:C3",channel=6i'


def test_pinned_ip_repaired_accepted():
    assert ("sensor/pinned/101", "11") in parse_datagram(b"101;21.43;45.2;712;380;11;-67;F09FC2A1B2C3;6")
    assert parse_datagram(b"101;21.43;45.2;712;380;3;-67;F09FC2A1B2C3;6") is None


def test_firmware_version_published_and_update_offered(tmp_path):
    msgs = parse_datagram(b"101;21.43;45.2;712;380;1;-67;F09FC2A1B2C3;6;261218-1405")
    assert ("sensor/fw/101", "261218-1405") in msgs
    assert reply(msgs, tmp_path) == b"OK"                      # nothing published
    (tmp_path / "101.version").write_text("261218-1405\n")
    (tmp_path / "101.bin").write_bytes(b"x")
    assert reply(msgs, tmp_path) == b"OK"                      # already on that version
    (tmp_path / "101.version").write_text("261219-0900\n")
    assert reply(msgs, tmp_path) == b"OK;UPDATE"
    old = parse_datagram(b"101;21.43;45.2;712;380;1;-67;F09FC2A1B2C3;6")
    assert reply(old, tmp_path) == b"OK"                       # no version field: cannot update
    assert parse_datagram(b"101;21.43;45.2;712;380;1;-67;F09FC2A1B2C3;6;bad version") is None


def test_pinned_after_announcement_accepted():
    for pinned in ("20", "21", "32"):
        assert parse_datagram(f"101;21;45;712;380;{pinned};-67".encode()) is not None
    assert parse_datagram(b"101;21;45;712;380;40;-67") is None


def test_site_image_and_room_override(tmp_path):
    msgs = parse_datagram(b"101;21.43;45.2;712;380;1;-67;F09FC2A1B2C3;6;261218-1405")
    (tmp_path / "all.version").write_text("261219-0900\n")
    (tmp_path / "all.bin").write_bytes(b"x")
    assert reply(msgs, tmp_path) == b"OK;UPDATE"                # site image for every room
    (tmp_path / "101.version").write_text("261218-1405\n")
    (tmp_path / "101.bin").write_bytes(b"y")
    assert reply(msgs, tmp_path) == b"OK"                       # room file wins: already on it
    assert image_for(102, tmp_path) == (tmp_path / "all.bin", "261219-0900")

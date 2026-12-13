from ltl_udp_bridge import line_protocol, parse_datagram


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
                b"101;1;1;700;1;1;-67;F09FC2A1B2C3;0", b"101;1;1;700;1;1;-67;F09FC2A1B2C3;6;1",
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

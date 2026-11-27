from ltl_udp_bridge import parse_datagram


def test_full_datagram():
    assert parse_datagram(b"101;21.43;45.2;712;380;1") == [
        ("sensor/temp/101", "21.43"), ("sensor/hum/101", "45.2"), ("sensor/volt/101", "712"),
        ("sensor/awake/101", "380"), ("sensor/pinned/101", "1"),
    ]


def test_sensor_read_failed_skips_temp_and_hum():
    topics = [t for t, _ in parse_datagram(b"7;;;690;1200;0")]
    assert topics == ["sensor/volt/007", "sensor/awake/007", "sensor/pinned/007"]


def test_malformed_datagrams_rejected():
    for bad in (b"", b"101;21.4;45;712;380", b"0;1;1;700;1;1", b"255;1;1;700;1;1",
                b"101;x;45;712;380;1", b"101;21;45;2000;380;1", b"101;21;45;712;380;2", b"\xff\xfe"):
        assert parse_datagram(bad) is None, bad

import sys
from pathlib import Path

sys.path.insert(0, str(Path(__file__).parent.parent))
from mqtt_consumer_to_ltl import read_points, to_ltl  # noqa: E402

# Flux CSV as InfluxDB's /api/v2/query returns it: annotations, one header per table, blank line between tables.
EXPORT = """\
#group,false,false,true,true,false,false,true,true,true,true
#datatype,string,long,dateTime:RFC3339,dateTime:RFC3339,dateTime:RFC3339,double,string,string,string,string
#default,_result,,,,,,,,,
,result,table,_start,_stop,_time,_value,_field,_measurement,host,topic
,,0,1970-01-01T00:00:00Z,2026-12-19T00:00:00Z,2026-12-18T20:07:01.123456789Z,21.04,value,mqtt_consumer,srv,sensor/temp/247
,,0,1970-01-01T00:00:00Z,2026-12-19T00:00:00Z,2026-12-18T20:12:01Z,21.1,value,mqtt_consumer,srv,sensor/temp/247

#group,false,false,true,true,false,false,true,true,true,true
#datatype,string,long,dateTime:RFC3339,dateTime:RFC3339,dateTime:RFC3339,double,string,string,string,string
#default,_result,,,,,,,,,
,result,table,_start,_stop,_time,_value,_field,_measurement,host,topic
,,1,1970-01-01T00:00:00Z,2026-12-19T00:00:00Z,2026-12-18T20:07:01.2Z,845,value,mqtt_consumer,srv,sensor/volt/247
,,2,1970-01-01T00:00:00Z,2026-12-19T00:00:00Z,2026-12-18T20:07:05Z,-61,value,mqtt_consumer,srv,sensor/rssi/101
,,3,1970-01-01T00:00:00Z,2026-12-19T00:00:00Z,2026-12-18T20:07:05Z,1,value,mqtt_consumer,srv,other/thing/1
"""


def test_read_points_skips_annotations_headers_and_foreign_topics():
    assert list(read_points(EXPORT.splitlines())) == [
        (1797624421123456789, 247, "temp", "21.04"),
        (1797624721000000000, 247, "temp", "21.1"),
        (1797624421200000000, 247, "volt", "845"),
        (1797624425000000000, 101, "rssi", "-61"),
    ]


def test_fields_of_one_wake_become_one_point_at_the_earliest_time():
    assert to_ltl(read_points(EXPORT.splitlines())) == [
        "ltl,room=101 rssi=-61i 1797624425000000000",
        "ltl,room=247 temp=21.04,volt=845i 1797624421123456789",
        "ltl,room=247 temp=21.1 1797624721000000000",
    ]


def test_same_field_twice_starts_a_new_point():
    pts = [(1_000_000_000, 101, "temp", "20.0"), (1_500_000_000, 101, "temp", "20.5")]
    assert to_ltl(pts) == ["ltl,room=101 temp=20.0 1000000000", "ltl,room=101 temp=20.5 1500000000"]


def test_room_tag_is_zero_padded_like_the_bridge():
    assert to_ltl([(1_000_000_000, 7, "temp", "20.0")]) == ["ltl,room=007 temp=20.0 1000000000"]

// LongTermEnvLogger V6 housing: fits boards V6 and V6.S, and V6.L with BOARD = "V6.L"
// Units mm. Model coordinates: X right, Y up (as mounted on the wall), Z out of the wall.
// The board sits rotated 180° compared with KiCad, so the SHT40 island points down:
//   X = 122.5 - x_kicad,   Y = y_kicad - 103
//
// Parts (set PART on the command line, e.g. -D 'PART="base"'):
//   "base"  housing with sensor chamber          print floor down
//   "lid"   lid with the panel channel           print outer face down (exported that way)
//   "plate" wall plate                           print back face down
//   "assembly" all parts in place (preview only); "lid_body" / "rails" are the lid split in two (renders)
//
// Panel: slides into the channel on the inside of the lid from the top edge; when the lid is on the base,
// the base's top wall closes the channel mouth, so the panel is held on all four edges without glue.
//
// Hardware: 5x M3 heat-set inserts, 5.7 mm long, Ø4.0 mm hole (4 in the base standoffs, 1 in the lock boss)
//           4x M3x35 countersunk (lid -> board -> inserts), 1x M3x10 (wall plate tab -> lock insert)
//           2x 4 mm countersunk wood screws + wall plugs for the plate

PART = "assembly";
BOARD = "V6";          // "V6" (also fits V6.S) or "V6.L" (LoRa, 95 x 56 mm, sits at the bottom)
$fn = 48;

// ---- parameters you may want to change --------------------------------------------------
panel_size = 50;      // 2 V mini panel, square
panel_t    = 2.65;    // measured; the channel adds pc = 0.3
joint_w    = 8;       // solder joint, middle of the leading edge (3.1 mm thick there): slit in the end shelf
fit        = 0.25;    // general printing clearance
insert_d   = 4.0;     // hole for the M3 heat-set insert (d3 in the insert table)
insert_l   = 5.7;     // insert length; holes are insert_l + 1 deep, walls around them >= 1.6 mm

// ---- board and housing ---------------------------------------------------------------------
pcb_w = 95; pcb_h = 70; pcb_t = 1.6;
wall = 2; floor_t = 2.5;
in_w = pcb_w + 2; in_h = pcb_h + 2;
out_w = in_w + 2 * wall; out_h = in_h + 2 * wall;   // 101 x 76
r_out = 4;
standoff_h = 6;                                     // 6 (V5: 5) leaves room for the lock insert under the board
pcb_z0 = floor_t + standoff_h;
pcb_z1 = pcb_z0 + pcb_t;
battery_z = pcb_z1 + 10.7;                          // 18650 axis in the Keystone 1042
battery_top = pcb_z1 + 21.5;
lid_z = battery_top + 1.2 + panel_t;                // underside of the lid = top of the walls
lid_t = 2.4;
L = BOARD == "V6.L";
holes = L ? [[42.5, -30], [-42.5, -30], [42.5, 16], [-42.5, 16]]
          : [[42.5, -30], [-42.5, -30], [42.5, 30], [-42.5, 30]];
bat_y = L ? 1.5 : 15.5;                              // 18650 axis (Y)

// sensor island (board slots from the edge to y_kicad 76): V6 at x_kicad 118.3 / 125.7, V6.L at 151.8 / 159.2
rib_x = L ? [-29.3, -36.7] : [4.2, -3.2]; rib_t = 0.6; rib_y1 = -27.4;
ch_x  = (rib_x[0] + rib_x[1]) / 2;                  // chamber centre
part_y = -27.0;                                     // inner chamber wall (Y centre), on the neck
part_x0 = min(rib_x) - 0.4; part_x1 = max(rib_x) + 0.4;
wake = L ? [-14.1, -29.25] : [-21, -29.25];
finger = [-3.5, bat_y + 0.05];

// panel channel: open towards the top wall, the base wall closes it
pc     = 0.3;                                       // clearance around the panel
hw     = panel_size / 2 + pc;                       // channel half width
ch_top = in_h / 2 - fit;                            // channel mouth, right at the base wall
ch_bot = ch_top - panel_size - 2 * pc;              // closed end
panel_c = [0, (ch_top + ch_bot) / 2];               // panel centre
frame_t = 2.4;
shelf  = 1.2;                                       // flat shelf the panel rests on (printed as a short overhang)
lip_h  = 1.2;                                       // 45° growth above the shelf
slot_z = lid_z - panel_t - pc;                      // back of the panel slot

// wall plate
plate_t = 4;
studs = [[-22, 22], [22, 22], [-22, -12], [22, -12]];
key_travel = 6;
plate_screw_y = 20;
screw_d = 4.5; screw_head_d = 8.6;
lock_x = 20;                                        // moved off-centre: the sensor vents are at X 0 now
lock_z = 4.5;
lock_boss_d = insert_d + 3.6;

module rrect(w, h, r) { offset(r) square([w - 2 * r, h - 2 * r], center = true); }
module obround(l, w) { hull() for (s = [-1, 1]) translate([s * (l - w) / 2, 0]) circle(d = w); }

// ---- base -----------------------------------------------------------------------------------
module base() {
    difference() {
        union() {
            linear_extrude(floor_t) rrect(out_w, out_h, r_out);
            linear_extrude(lid_z) difference() { rrect(out_w, out_h, r_out); rrect(in_w, in_h, r_out - wall); }
            for (h = holes) translate([h[0], h[1], 0]) cylinder(d = 8, h = pcb_z0);
            for (x = rib_x) translate([x - rib_t / 2, -in_h / 2, 0]) cube([rib_t, rib_y1 + in_h / 2, lid_z - 2.4]);
            translate([part_x0, part_y - 0.5, 0]) cube([part_x1 - part_x0, 1.0, pcb_z0 - 0.3]);
            // boss for the lock insert: hole insert_l + 1 deep from the outer face, 1 mm closed behind it
            translate([lock_x, -in_h / 2 - 0.1, lock_z]) rotate([-90, 0, 0]) cylinder(d = lock_boss_d, h = insert_l + 2 - wall + 0.1);
            translate([lock_x - lock_boss_d / 2, -in_h / 2 - 0.1, 0]) cube([lock_boss_d, insert_l + 2 - wall + 0.1, lock_z]);
        }
        for (h = holes) translate([h[0], h[1], pcb_z0 - insert_l - 1]) cylinder(d = insert_d, h = insert_l + 2);
        // chamber inlets: 2 x 6 rectangular holes 2 x 3 mm (short 2 mm bridges instead of long slits)
        for (x = [-1.6, 1.6], i = [0 : 5]) translate([ch_x + x - 1, -out_h / 2 - 1, 4 + 4.5 * i]) cube([2, wall + 2, 3]);
        translate([lock_x, -out_h / 2 - 1, lock_z]) rotate([-90, 0, 0]) cylinder(d = insert_d, h = insert_l + 1 + 1);
        for (st = studs) translate([st[0], st[1], -1]) {
            translate([0, -key_travel, 0]) cylinder(d = 9.6, h = floor_t + 2);
            hull() for (y = [-key_travel, 0]) translate([0, y, 0]) cylinder(d = 5.4, h = floor_t + 2);
        }
        translate([finger[0], finger[1], -1]) linear_extrude(floor_t + 2) obround(20, 8);
    }
}

// ---- lid ------------------------------------------------------------------------------------
module lid_body() {
    difference() {
        union() {
            translate([0, 0, lid_z]) linear_extrude(lid_t) rrect(out_w, out_h, r_out);
            // alignment rim, open where the panel channel meets the top wall
            translate([0, 0, lid_z - 2]) linear_extrude(2) difference() {
                rrect(in_w - 2 * fit, in_h - 2 * fit, 1.8);
                rrect(in_w - 2 * fit - 2.4, in_h - 2 * fit - 2.4, 0.6);
                translate([-hw - frame_t, ch_bot]) square([2 * (hw + frame_t), in_h]);
            }
            for (h = holes) translate([h[0], h[1], pcb_z1]) cylinder(d = 6.2, h = lid_z - pcb_z1);
            translate([part_x0, part_y - 0.5, pcb_z1 + 0.3]) cube([part_x1 - part_x0, 1.0, lid_z - pcb_z1 - 0.3]);
            translate([wake[0], wake[1], pcb_z1 + 7]) cylinder(d = 5.2, h = lid_z - pcb_z1 - 7);
        }
        translate([panel_c[0], panel_c[1], lid_z - 1]) linear_extrude(lid_t + 2) rrect(panel_size - 4, panel_size - 4, 2);
        for (h = holes) translate([h[0], h[1], 0]) {
            translate([0, 0, pcb_z1 - 1]) cylinder(d = 3.4, h = 40);
            translate([0, 0, lid_z + lid_t - 1.8]) cylinder(d1 = 3.4, d2 = 6.6, h = 1.81);
        }
        translate([wake[0], wake[1], 0]) cylinder(d = 3.2, h = 60);
        // chamber outlets above the SHT40: 2 x 2 round holes Ø2.5
        for (x = [-1.7, 1.7], y = [-32.6, -29.4]) translate([ch_x + x, y, lid_z - 3]) cylinder(d = 2.5, h = lid_t + 4);
    }
}

// panel channel: three-sided frame, shelf + 45° lip, cut where the 18650 passes
module rails() {
    zb = slot_z - lip_h;
    difference() {
        translate([-hw - frame_t, ch_bot - frame_t, zb]) cube([2 * (hw + frame_t), ch_top - ch_bot + frame_t, lid_z - zb]);
        translate([-hw, ch_bot, slot_z]) cube([2 * hw, 60, panel_t + pc + 0.01]);
        hull() {
            translate([-hw + shelf, ch_bot + shelf, slot_z - 0.01]) cube([2 * (hw - shelf), 60, 0.02]);
            translate([-hw + shelf + lip_h, ch_bot + shelf + lip_h, zb - 0.01]) cube([2 * (hw - shelf - lip_h), 60, 0.02]);
        }
        translate([0, bat_y, battery_z]) rotate([0, 90, 0]) cylinder(d = 18.4 + 3, h = 80, center = true);
        // slit for the solder joint; the trailing edge has no shelf, so its joint needs nothing
        translate([-joint_w / 2 - 1, ch_bot - 0.01, zb - 0.01]) cube([joint_w + 2, shelf + lip_h + 0.02, lip_h + 0.02]);
    }
}

module lid() { lid_body(); rails(); }

// ---- wall plate -----------------------------------------------------------------------------
module plate() {
    ledge_top = lock_z + 4.5;
    difference() {
        union() {
            translate([0, 0, -plate_t]) linear_extrude(plate_t) {
                rrect(in_w, in_h, 3);
                translate([lock_x - 8, -out_h / 2 - 4.3]) square([16, 8]);
            }
            translate([lock_x - 8, -out_h / 2 - 4.3, -plate_t]) cube([16, 4, plate_t + ledge_top]);
            for (st = studs) translate([st[0], st[1], 0]) {
                cylinder(d = 5, h = floor_t + 0.4);
                translate([0, 0, floor_t + 0.4]) cylinder(d1 = 5, d2 = 9, h = 2);
            }
        }
        for (y = [-plate_screw_y, plate_screw_y]) translate([0, y, -plate_t - 1]) {
            cylinder(d = screw_d, h = plate_t + 2);
            cs = (screw_head_d - screw_d) / 2;
            translate([0, 0, plate_t + 1 - cs]) cylinder(d1 = screw_d, d2 = screw_head_d, h = cs + 0.01);
        }
        translate([lock_x, -out_h / 2 - 5, lock_z]) rotate([-90, 0, 0]) cylinder(d = 3.4, h = 6);
    }
}

echo(str("height ", lid_z + lid_t, " mm; M3x35 tip at Z ", lid_z + lid_t - 35, ", standoff insert from Z ", pcb_z0 - insert_l, " to ", pcb_z0));

if (PART == "base") base();
else if (PART == "lid") translate([0, 0, lid_z + lid_t]) rotate([180, 0, 0]) lid();
else if (PART == "lid_body") lid_body();
else if (PART == "rails") rails();
else if (PART == "plate") translate([0, 0, plate_t]) plate();
else if (PART == "assembly") { base(); lid(); plate(); }

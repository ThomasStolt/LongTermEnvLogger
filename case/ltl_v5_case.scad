// LongTermEnvLogger V5 housing: sensor chamber + wall plate (concept C + B)
// Units mm. Model coordinates: X right, Y up (as mounted on the wall), Z out of the wall.
// The board sits rotated 180° compared with KiCad, so the SHT40 island points down:
//   X = 122.5 - x_kicad,   Y = y_kicad - 103
//
// Parts (set PART on the command line, e.g. -D 'PART="base"'):
//   "base"  housing with sensor chamber      print floor down
//   "lid"   lid with solar panel pocket       print outer face down
//   "plate" wall plate                        print back face down
//   "assembly" all parts in place (preview only)
//
// Hardware: 4x M3x35 countersunk (lid -> board -> base standoffs, self-tapping into 2.5 mm holes)
//           1x M3x12 (wall plate ledge -> base, locks the housing on the plate)
//           2x 4 mm countersunk wood screws + wall plugs for the plate

PART = "assembly";
$fn = 48;

// ---- parameters you may want to change --------------------------------------------------
panel_size = 50;      // 2 V mini panel, square
panel_t    = 2.8;     // measure your panel and set this
panel_y    = 4.5;     // panel centre (Y)
fit        = 0.25;    // general printing clearance

// ---- board and housing ---------------------------------------------------------------------
pcb_w = 95; pcb_h = 70; pcb_t = 1.6;
wall = 2; floor_t = 2.5;
in_w = pcb_w + 2; in_h = pcb_h + 2;                 // 1 mm around the board
out_w = in_w + 2 * wall; out_h = in_h + 2 * wall;   // 101 x 76
r_out = 4;
standoff_h = 5;
pcb_z0 = floor_t + standoff_h;                      // 7.5
pcb_z1 = pcb_z0 + pcb_t;                            // 9.1
battery_top = pcb_z1 + 21.5;                        // 18650 in Keystone 1042
lid_z = battery_top + 1.2 + panel_t;                // underside of the lid = top of the walls
lid_t = 2.4;
holes = [[42.5, -30], [-42.5, -30], [42.5, 30], [-42.5, 30]];   // board M3 holes

// sensor island (board slots at x_kicad 148.7 / 141.3, from the edge to y_kicad 75.7)
rib_x = [-26.2, -18.8]; rib_t = 0.6; rib_y1 = -27.4;
part_y = -26.6;                                     // inner chamber wall (Y centre)
wake = [-14.1, -29.25];                             // WAKE button
finger = [-3.5, 15.55];                             // finger hole below the 18650

// wall plate
plate_t = 4;
studs = [[-22, 22], [22, 22], [-22, -12], [22, -12]];   // final stud positions (4 for a firmer hold)
key_travel = 6;
plate_screw_y = 20;
screw_d = 4.5; screw_head_d = 8.6;                  // 4 mm countersunk wall screws
lock_z = 4.6;                                       // lock screw axis height

module rrect(w, h, r) { offset(r) square([w - 2 * r, h - 2 * r], center = true); }
module obround(l, w) { hull() for (s = [-1, 1]) translate([s * (l - w) / 2, 0]) circle(d = w); }

// ---- base -----------------------------------------------------------------------------------
module base() {
    difference() {
        union() {
            linear_extrude(floor_t) rrect(out_w, out_h, r_out);
            linear_extrude(lid_z) difference() { rrect(out_w, out_h, r_out); rrect(in_w, in_h, r_out - wall); }
            for (h = holes) translate([h[0], h[1], 0]) cylinder(d = 6, h = pcb_z0);
            // sensor chamber: two ribs through the island slots, inner wall under the board
            for (x = rib_x) translate([x - rib_t / 2, -in_h / 2, 0]) cube([rib_t, rib_y1 + in_h / 2, lid_z - 2.4]);
            translate([-26.6, part_y - 0.6, 0]) cube([8.2, 1.2, pcb_z0 - 0.3]);
            // boss for the lock screw (from below through the wall plate ledge)
            translate([0, -in_h / 2 - 0.1, lock_z]) rotate([-90, 0, 0]) cylinder(r = 2.6, h = 5);
        }
        // self-tapping M3 holes in the standoffs
        for (h = holes) translate([h[0], h[1], 1]) cylinder(d = 2.5, h = pcb_z0);
        // chamber vents in the bottom wall
        for (x = [-24.6, -23.2, -21.8, -20.4]) translate([x - 0.5, -out_h / 2 - 1, 4]) cube([1.0, wall + 2, lid_z - 8]);
        // lock screw pilot hole
        translate([0, -out_h / 2 - 1, lock_z]) rotate([-90, 0, 0]) cylinder(d = 2.5, h = 8);
        // keyholes for the wall plate studs: big hole, slot up to the final stud position
        for (st = studs) translate([st[0], st[1], -1]) {
            translate([0, -key_travel, 0]) cylinder(d = 9.6, h = floor_t + 2);
            hull() for (y = [-key_travel, 0]) translate([0, y, 0]) cylinder(d = 5.4, h = floor_t + 2);
        }
        // finger hole to push the cell out (matches the board's hole)
        translate([finger[0], finger[1], -1]) linear_extrude(floor_t + 2) obround(20, 8);
    }
}

// ---- lid ------------------------------------------------------------------------------------
module lid() {
    pocket = panel_size + 0.6;
    difference() {
        union() {
            translate([0, 0, lid_z]) linear_extrude(lid_t) rrect(out_w, out_h, r_out);
            // alignment rim inside the walls
            translate([0, 0, lid_z - 2]) linear_extrude(2)
                difference() { rrect(in_w - 2 * fit, in_h - 2 * fit, 1.8); rrect(in_w - 2 * fit - 2.4, in_h - 2 * fit - 2.4, 0.6); }
            // panel pocket frame
            translate([0, panel_y, lid_z - panel_t]) linear_extrude(panel_t)
                difference() { square(pocket + 2.4, center = true); square(pocket, center = true); }
            // screw columns down to the board (clamp it onto the base standoffs)
            for (h = holes) translate([h[0], h[1], pcb_z1]) cylinder(d = 6.2, h = lid_z - pcb_z1);
            // chamber: inner wall from the lid down to just above the board
            translate([-26.6, part_y - 0.6, pcb_z1 + 0.3]) cube([8.2, 1.2, lid_z - pcb_z1 - 0.3]);
            // guide tube for pressing WAKE with a pen
            translate([wake[0], wake[1], pcb_z1 + 7]) cylinder(d = 5.2, h = lid_z - pcb_z1 - 7);
        }
        // panel window (2 mm lip) and cable notch towards J3 (top left)
        translate([0, panel_y, lid_z - 1]) linear_extrude(lid_t + 2) rrect(panel_size - 4, panel_size - 4, 2);
        translate([-(pocket / 2 + 2), panel_y + 15, lid_z - panel_t - 1]) cube([3, 7, panel_t + 1]);
        // M3 countersunk screws
        for (h = holes) translate([h[0], h[1], 0]) {
            translate([0, 0, pcb_z1 - 1]) cylinder(d = 3.4, h = 40);
            translate([0, 0, lid_z + lid_t - 1.8]) cylinder(d1 = 3.4, d2 = 6.6, h = 1.81);
        }
        // WAKE pin hole
        translate([wake[0], wake[1], 0]) cylinder(d = 3.2, h = 60);
        // chamber vents above the SHT40
        for (x = [-24.4, -22.8, -21.2]) translate([x - 0.5, -33.8, lid_z - 3]) cube([1.0, 5.5, lid_t + 4]);
    }
}

// ---- wall plate -----------------------------------------------------------------------------
module plate() {
    difference() {
        union() {
            translate([0, 0, -plate_t]) linear_extrude(plate_t) {
                rrect(in_w, in_h, 3);
                translate([-8, -out_h / 2 - 4.3]) square([16, 8]);
            }
            // ledge under the housing for the lock screw
            translate([-8, -out_h / 2 - 4.3, -plate_t]) cube([16, 4, plate_t + 9.5]);
            // mushroom studs: neck through the keyhole slot, 45° cap rests on the floor
            for (st = studs) translate([st[0], st[1], 0]) {
                cylinder(d = 5, h = floor_t + 0.4);
                translate([0, 0, floor_t + 0.4]) cylinder(d1 = 5, d2 = 9, h = 2);
            }
        }
        // countersunk holes for 4 mm wall screws, flush with the front face
        for (y = [-plate_screw_y, plate_screw_y]) translate([0, y, -plate_t - 1]) {
            cylinder(d = screw_d, h = plate_t + 2);
            cs = (screw_head_d - screw_d) / 2;   // 90° countersink depth
            translate([0, 0, plate_t + 1 - cs]) cylinder(d1 = screw_d, d2 = screw_head_d, h = cs + 0.01);
        }
        // lock screw (M3 from below into the base boss)
        translate([0, -out_h / 2 - 5, lock_z]) rotate([-90, 0, 0]) cylinder(d = 3.4, h = 6);
    }
}

// ---- board stand-in for the assembly preview ------------------------------------------------
module board() {
    color("darkgreen") translate([0, 0, pcb_z0]) linear_extrude(pcb_t) difference() {
        rrect(pcb_w, pcb_h, 3);
        for (h = holes) translate(h) circle(d = 3.2);
        for (x = rib_x) translate([x - 0.5, -36]) square([1, 8.6]);
        translate(finger) obround(20, 8);
    }
    color("steelblue") translate([-3.5, 15.5, pcb_z1 + 10.7]) rotate([0, 90, 0]) cylinder(d = 18.4, h = 65, center = true);
    color("dimgray") translate([-35.4, -10.8, pcb_z1 + 1.6]) cube([24, 16, 3.2], center = true);
}

if (PART == "base") base();
else if (PART == "lid") translate([0, 0, lid_z + lid_t]) rotate([180, 0, 0]) lid();
else if (PART == "plate") translate([0, 0, plate_t]) plate();
else {
    color("gainsboro") base();
    board();
    color("whitesmoke", 0.6) lid();
    color("tan") plate();
    color("midnightblue") translate([0, panel_y, lid_z - panel_t]) linear_extrude(panel_t) square(panel_size, center = true);
}

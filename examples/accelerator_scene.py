import bpy
import math
import random
from mathutils import Vector

# Tiny Helper · AI Accelerator — procedural product visualization
# All geometry, materials, lighting and typography are generated here.

random.seed(27)
bpy.ops.object.select_all(action='SELECT')
bpy.ops.object.delete(use_global=False)
for datablocks in (bpy.data.meshes, bpy.data.curves, bpy.data.materials, bpy.data.cameras, bpy.data.lights):
    for block in list(datablocks):
        if block.users == 0:
            datablocks.remove(block)

scene = bpy.context.scene
scene.render.engine = 'CYCLES'
scene.cycles.device = 'CPU'
scene.cycles.samples = 28
scene.cycles.use_denoising = False
scene.cycles.adaptive_threshold = 0.035
scene.cycles.max_bounces = 6
scene.cycles.diffuse_bounces = 3
scene.cycles.glossy_bounces = 4
scene.cycles.transmission_bounces = 2
scene.render.resolution_x = 1100
scene.render.resolution_y = 900
scene.render.resolution_percentage = 100
scene.render.image_settings.file_format = 'PNG'
scene.render.image_settings.color_mode = 'RGB'
scene.render.image_settings.color_depth = '8'
scene.render.film_transparent = False
scene.render.filepath = '/work/chip.png'
scene.view_settings.view_transform = 'AgX'
scene.view_settings.look = 'AgX - Medium High Contrast'
scene.view_settings.exposure = 0.35
scene.view_settings.gamma = 1.0
scene.world.color = (0.008, 0.012, 0.025)
scene.world.use_nodes = True
world_bg = scene.world.node_tree.nodes.get('Background')
world_bg.inputs['Color'].default_value = (0.012, 0.022, 0.055, 1)
world_bg.inputs['Strength'].default_value = 0.32


def mat(name, color, metallic=0.0, roughness=0.4, coat=0.0, emission=None, strength=0.0):
    m = bpy.data.materials.new(name)
    m.use_nodes = True
    p = m.node_tree.nodes.get('Principled BSDF')
    p.inputs['Base Color'].default_value = (*color, 1)
    p.inputs['Metallic'].default_value = metallic
    p.inputs['Roughness'].default_value = roughness
    p.inputs['Coat Weight'].default_value = coat
    p.inputs['Coat Roughness'].default_value = 0.16
    if emission:
        p.inputs['Emission Color'].default_value = (*emission, 1)
        p.inputs['Emission Strength'].default_value = strength
    return m


def assign(obj, material):
    obj.data.materials.append(material)
    return obj


def bevel(obj, width, segments=3):
    mod = obj.modifiers.new('Precision edge radii', 'BEVEL')
    mod.width = width
    mod.segments = segments
    mod.limit_method = 'ANGLE'
    mod.angle_limit = math.radians(25)
    mod.harden_normals = True
    return obj


def box(name, loc, dims, material, radius=0.0, segments=3):
    bpy.ops.mesh.primitive_cube_add(size=1, location=loc)
    obj = bpy.context.object
    obj.name = name
    obj.dimensions = dims
    bpy.ops.object.transform_apply(location=False, rotation=False, scale=True)
    if radius:
        bevel(obj, radius, segments)
    assign(obj, material)
    return obj


def cylinder(name, loc, radius, depth, material, vertices=24, edge=0.0):
    bpy.ops.mesh.primitive_cylinder_add(vertices=vertices, radius=radius, depth=depth, location=loc)
    obj = bpy.context.object
    obj.name = name
    if edge:
        bevel(obj, edge, 2)
    assign(obj, material)
    return obj


def wire(name, points, radius, material, cyclic=False):
    curve = bpy.data.curves.new(name, 'CURVE')
    curve.dimensions = '3D'
    curve.resolution_u = 1
    curve.bevel_depth = radius
    curve.bevel_resolution = 2
    curve.resolution_u = 1
    spline = curve.splines.new('POLY')
    spline.points.add(len(points) - 1)
    for p, co in zip(spline.points, points):
        p.co = (*co, 1)
    spline.use_cyclic_u = cyclic
    obj = bpy.data.objects.new(name, curve)
    scene.collection.objects.link(obj)
    assign(obj, material)
    return obj


def text(name, body, loc, size, material, align='CENTER', spacing=1.0):
    curve = bpy.data.curves.new(name, 'FONT')
    curve.body = body
    curve.align_x = align
    curve.align_y = 'CENTER'
    curve.size = size
    curve.space_character = spacing
    curve.extrude = 0.0015
    curve.bevel_depth = 0.0005
    curve.bevel_resolution = 1
    obj = bpy.data.objects.new(name, curve)
    scene.collection.objects.link(obj)
    obj.location = loc
    assign(obj, material)
    return obj


# Materials: satin solder mask, machined metal, ceramic, and restrained accents.
mask = mat('PCB | midnight solder mask', (0.006, 0.012, 0.022), 0.28, 0.29, 0.32)
mask_edge = mat('PCB | exposed laminate edge', (0.018, 0.027, 0.039), 0.15, 0.38)
copper = mat('ENIG | warm copper gold', (0.72, 0.39, 0.13), 0.82, 0.25)
gold = mat('ENIG | pale gold', (0.86, 0.62, 0.29), 0.86, 0.22)
silver = mat('Machined silver', (0.56, 0.66, 0.72), 0.88, 0.23)
darkmetal = mat('Anodized graphite', (0.025, 0.036, 0.052), 0.78, 0.27)
black = mat('Ceramic | obsidian', (0.008, 0.012, 0.019), 0.25, 0.24, 0.35)
chip = mat('Ceramic | blue black', (0.012, 0.028, 0.045), 0.42, 0.22, 0.4)
cyan = mat('Accent | glacial cyan', (0.025, 0.42, 0.55), 0.55, 0.22, 0.3, (0.02, 0.55, 0.72), 0.45)
cyan_soft = mat('Accent | muted teal', (0.025, 0.16, 0.20), 0.55, 0.28)
ink = mat('Marking | cool white', (0.55, 0.72, 0.78), 0.25, 0.34)
ink_dim = mat('Marking | slate', (0.16, 0.27, 0.33), 0.3, 0.38)
orange = mat('Accent | copper orange', (0.72, 0.19, 0.045), 0.55, 0.27)
floor_mat = mat('Studio | deep navy', (0.008, 0.016, 0.035), 0.12, 0.34, 0.12)

# Studio floor and PCB substrate.
box('Studio_Floor', (0, 0, -0.19), (200, 200, 0.1), floor_mat)
board = box('PCB_Substrate', (0, 0, 0.0), (12.0, 8.0, 0.30), mask, 0.16, 5)
box('PCB_Laminate_Edge', (0, 0, -0.035), (11.94, 7.94, 0.105), mask_edge, 0.13, 4)
box('PCB_Inner_Keepout', (0, 0, 0.154), (11.45, 7.45, 0.012), mask, 0.10, 3)

# Fine perimeter traces and registration marks.
for i in range(12):
    x = -4.95 + i * 0.9
    wire('Perimeter_Trace_Top_%02d' % i, [(x, 3.55, 0.166), (x, 3.72, 0.166), (x + 0.12, 3.84, 0.166)], 0.012, copper)
    wire('Perimeter_Trace_Bottom_%02d' % i, [(x, -3.55, 0.166), (x, -3.72, 0.166), (x + 0.12, -3.84, 0.166)], 0.012, copper)
for i in range(8):
    y = -2.8 + i * 0.8
    wire('Perimeter_Trace_Left_%02d' % i, [(-5.55, y, 0.166), (-5.72, y, 0.166), (-5.84, y + 0.12, 0.166)], 0.012, copper)
    wire('Perimeter_Trace_Right_%02d' % i, [(5.55, y, 0.166), (5.72, y, 0.166), (5.84, y + 0.12, 0.166)], 0.012, copper)
for x in (-5.55, 5.55):
    for y in (-3.55, 3.55):
        cylinder('Mounting_Pad', (x, y, 0.168), 0.19, 0.025, gold, 24, 0.008)
        cylinder('Mounting_Hole', (x, y, 0.184), 0.095, 0.012, black, 24, 0.004)

# Central compute package: substrate, interposer, die, lid frame and heat spreader.
box('CORE_Substrate', (0, 0, 0.225), (3.55, 3.55, 0.14), chip, 0.12, 4)
box('CORE_Interposer', (0, 0, 0.315), (2.92, 2.92, 0.075), darkmetal, 0.065, 3)
box('CORE', (0, 0, 0.405), (2.38, 2.38, 0.14), black, 0.085, 4)
box('CORE_Silver_Frame', (0, 0, 0.485), (2.08, 2.08, 0.045), silver, 0.055, 3)
box('CORE_Compute_Die', (0, 0, 0.525), (1.72, 1.72, 0.065), chip, 0.045, 3)
box('CORE_Inner_Plate', (0, 0, 0.568), (1.30, 1.30, 0.035), darkmetal, 0.04, 3)
box('CORE_Heat_Spreader', (0, 0, 0.598), (0.92, 0.92, 0.035), silver, 0.035, 3)
box('CORE_Teal_Inlay', (0, 0, 0.622), (0.64, 0.64, 0.018), cyan, 0.025, 3)
box('CORE_Center_Logo', (0, 0, 0.635), (0.29, 0.29, 0.012), black, 0.018, 2)
text('CORE_Marking', 'CORE', (0, -0.94, 0.565), 0.145, ink, spacing=1.18)
text('CORE_Submark', 'TH / 01', (0, 0.94, 0.565), 0.085, ink_dim, spacing=1.15)
for i in range(9):
    t = -0.72 + i * 0.18
    for s in (-1, 1):
        box('CORE_Contact', (t, s * 1.56, 0.305), (0.075, 0.16, 0.035), gold, 0.012, 2)
        box('CORE_Contact', (s * 1.56, t, 0.305), (0.16, 0.075, 0.035), gold, 0.012, 2)
for i in range(4):
    t = -0.45 + i * 0.30
    box('CORE_Die_Channel', (t, 0, 0.563), (0.025, 1.22, 0.008), cyan_soft, 0.004, 2)
    box('CORE_Die_Channel', (0, t, 0.563), (1.22, 0.025, 0.008), cyan_soft, 0.004, 2)

# Four independent KV cache chiplets, each with its own package and contacts.
memory_positions = [(-3.65, 1.95), (3.65, 1.95), (-3.65, -1.95), (3.65, -1.95)]
for idx, (mx, my) in enumerate(memory_positions, 1):
    box('Memory_%d_Substrate' % idx, (mx, my, 0.205), (2.18, 1.72, 0.105), chip, 0.09, 3)
    box('Memory_%d' % idx, (mx, my, 0.305), (1.78, 1.32, 0.13), black, 0.075, 4)
    box('Memory_%d_Silver_Rim' % idx, (mx, my, 0.378), (1.48, 1.02, 0.028), silver, 0.04, 3)
    box('Memory_%d_Ceramic_Cap' % idx, (mx, my, 0.402), (1.30, 0.84, 0.032), chip, 0.035, 3)
    box('Memory_%d_Teal_Stripe' % idx, (mx, my + 0.31, 0.422), (0.92, 0.045, 0.012), cyan, 0.012, 2)
    text('Memory_%d_Marking' % idx, 'KV CACHE', (mx, my - 0.04, 0.422), 0.145, ink, spacing=1.12)
    text('Memory_%d_Index' % idx, '0%d' % idx, (mx + 0.49, my - 0.27, 0.422), 0.065, ink_dim)
    for j in range(7):
        t = -0.72 + j * 0.24
        for s in (-1, 1):
            box('Memory_%d_Contact' % idx, (mx + t, my + s * 0.78, 0.265), (0.095, 0.13, 0.03), gold, 0.012, 2)
            box('Memory_%d_Contact' % idx, (mx + s * 0.98, my + t * 0.72, 0.265), (0.13, 0.095, 0.03), gold, 0.012, 2)

# Ordered copper-gold routing: four parallel lanes from each chiplet to the core.
for idx, (mx, my) in enumerate(memory_positions, 1):
    sx = 1 if mx > 0 else -1
    sy = 1 if my > 0 else -1
    for lane in range(4):
        offset = (lane - 1.5) * 0.115
        start_x = mx - sx * 1.02
        end_x = sx * 1.88
        start_y = my + offset
        end_y = sy * (1.18 + lane * 0.115)
        bend_x = sx * (2.48 + lane * 0.115)
        pts = [(start_x, start_y, 0.174), (bend_x, start_y, 0.174),
               (bend_x, end_y, 0.174), (end_x, end_y, 0.174)]
        wire('Route_%d_Lane_%d' % (idx, lane + 1), pts, 0.018, copper if lane % 2 == 0 else gold)
        cylinder('Route_%d_Via_%d' % (idx, lane + 1), (start_x, start_y, 0.183), 0.045, 0.025, gold, 16, 0.006)
        cylinder('Route_%d_Via_%d' % (idx, lane + 1), (end_x, end_y, 0.183), 0.045, 0.025, gold, 16, 0.006)

# Secondary bus traces and small passive components around the package.
for side in (-1, 1):
    for i in range(8):
        y = -0.84 + i * 0.24
        wire('Core_Bus_%s_%02d' % ('L' if side < 0 else 'R', i),
             [(side * 1.95, y, 0.172), (side * (2.25 + 0.04 * (i % 3)), y, 0.172),
              (side * (2.42 + 0.04 * (i % 3)), y + 0.12, 0.172)], 0.014, copper)
    for i in range(6):
        x = -0.75 + i * 0.30
        wire('Core_Bus_%s_%02d' % ('B' if side < 0 else 'T', i),
             [(x, side * 1.95, 0.172), (x, side * 2.25, 0.172),
              (x + 0.10, side * 2.42, 0.172)], 0.014, copper)

for i in range(10):
    x = -4.5 + i * 1.0
    for y in (-3.12, 3.12):
        box('Decoupling_Cap', (x, y, 0.205), (0.28, 0.13, 0.085), darkmetal, 0.025, 2)
        box('Decoupling_Cap_Terminal', (x - 0.105, y, 0.25), (0.055, 0.135, 0.025), silver, 0.01, 2)
        box('Decoupling_Cap_Terminal', (x + 0.105, y, 0.25), (0.055, 0.135, 0.025), silver, 0.01, 2)

# Edge connector and restrained board typography.
box('Edge_Connector_Housing', (0, -3.72, 0.23), (3.25, 0.42, 0.22), darkmetal, 0.065, 3)
box('Edge_Connector_Slot', (0, -3.72, 0.35), (2.82, 0.12, 0.025), black, 0.025, 2)
for i in range(18):
    x = -1.36 + i * 0.16
    box('Edge_Connector_Pin', (x, -3.72, 0.365), (0.065, 0.19, 0.018), gold, 0.008, 2)
text('Board_Title', 'Tiny Helper', (-5.15, 3.48, 0.177), 0.30, ink, 'LEFT', 1.04)
text('Board_Subtitle', 'AI ACCELERATOR  /  CONCEPT SILICON', (-5.14, 3.22, 0.177), 0.092, ink_dim, 'LEFT', 1.12)
text('Board_Revision', 'TH-A1   /   01', (5.15, 3.48, 0.177), 0.10, ink_dim, 'RIGHT', 1.1)
for i in range(3):
    box('Status_Bar', (4.72 + i * 0.16, 3.22, 0.177), (0.11, 0.035, 0.012), cyan if i == 0 else ink_dim, 0.01, 2)

# Camera: orthographic three-quarter product view.
bpy.ops.object.camera_add(location=(11.5, -15.5, 15.0))
cam = bpy.context.object
cam.name = 'Camera_Product_Ortho'
target = Vector((0, 0, 0.15))
cam.rotation_euler = (target - cam.location).to_track_quat('-Z', 'Y').to_euler()
cam.data.type = 'ORTHO'
cam.data.ortho_scale = 15.6
cam.data.lens = 50
cam.data.dof.use_dof = True
cam.data.dof.focus_distance = (target - cam.location).length
cam.data.dof.aperture_fstop = 11.0
scene.camera = cam


def area(name, loc, target, color, power, size, size_y=None):
    data = bpy.data.lights.new(name, 'AREA')
    data.energy = power
    data.color = color
    data.shape = 'RECTANGLE' if size_y else 'DISK'
    data.size = size
    if size_y:
        data.size_y = size_y
    obj = bpy.data.objects.new(name, data)
    scene.collection.objects.link(obj)
    obj.location = loc
    obj.rotation_euler = (Vector(target) - obj.location).to_track_quat('-Z', 'Y').to_euler()
    return obj


area('Key_Cool_Cyan', (-5, -4, 10), (0, 0, 0), (0.48, 0.78, 1.0), 1550, 7.0, 5.0)
area('Rim_Warm_Orange', (6, 5, 6), (0, 0, 0.2), (1.0, 0.36, 0.12), 1250, 5.0, 3.0)
area('Fill_Softbox', (1, -7, 8), (0, 0, 0), (0.72, 0.86, 1.0), 650, 8.0, 4.0)
area('Top_Strip', (-1, 2, 11), (0, 0, 0), (0.75, 0.9, 1.0), 700, 8.0, 2.0)

# Save editable scene first, then render the actual PNG.
bpy.ops.wm.save_as_mainfile(filepath='/work/chip.blend')
print('OBJECT_COUNT:', len(scene.objects))
print('BLEND_OUTPUT: /work/chip.blend')
print('PNG_OUTPUT: /work/chip.png')
scene.render.filepath = '/work/chip.png'
bpy.ops.render.render(write_still=True)
print('RENDER_COMPLETE: /work/chip.png')

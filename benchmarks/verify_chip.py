import bpy, json
s=bpy.context.scene
names=set(bpy.data.objects.keys())
needed={'CORE','Memory_1','Memory_2','Memory_3','Memory_4'}
print('TINY_CHIP_VERIFY '+json.dumps({'objects':len(s.objects),'mesh_count':sum(x.type=='MESH' for x in s.objects),'core_and_memory':sorted(needed&names),'camera':s.camera.name if s.camera else None,'lights':sum(x.type=='LIGHT' for x in s.objects),'resolution':[s.render.resolution_x,s.render.resolution_y],'engine':s.render.engine,'scene_verified':needed<=names and len(s.objects)>=30 and s.camera is not None and (s.render.resolution_x,s.render.resolution_y)==(1100,900)}))
assert needed<=names and len(s.objects)>=30 and s.camera is not None and (s.render.resolution_x,s.render.resolution_y)==(1100,900)

import copy
import unittest

from export_transmission_preview import REVIEWED, SOURCE, export


class TransmissionExportTests(unittest.TestCase):
    def fixture(self):
        signals=[]
        for i,(key,(did,length)) in enumerate(REVIEWED.items()):
            signals.append(dict(signal_key=key,data_id=did,support_condition_key=0,
                first_bit=0,last_bit=length*8-1,data_id_variants=[dict(support_mode=0)],
                physical_variants=[dict(sign_mode=0,multiplier=1,divisor=1,offset=0,
                    decimal_places=0,unit_variants=[dict(name='rpm')])],
                name='Synthetic signal',source_row=i,display_pattern_key=0))
        signals[-1].update(display_pattern_key=225,display_pattern_variants=[
            dict(exception_id=0,exception_flag=0,value=4,name='4th',source_row=9)])
        return dict(source_sha256=SOURCE,variables_source_sha256='synthetic',signals=signals)

    def test_preserves_provenance_and_explicit_lengths(self):
        result=export(self.fixture())
        self.assertEqual(len(result['parameters']),8)
        self.assertEqual(result['parameters'][0]['body_bytes'],2)
        self.assertEqual(result['parameters'][-1]['display_pattern']['entries'][0]['label'],'4th')
        self.assertEqual(result['source_sha256'],SOURCE)

    def test_refuses_changed_or_ambiguous_contracts(self):
        for mode in ['source','duplicate','missing','layout','condition','physical','support','pattern','pattern-condition','pattern-duplicate']:
            with self.subTest(mode=mode):
                f=self.fixture();s=f['signals'][0];last=f['signals'][-1]
                if mode=='source':f['source_sha256']='different'
                if mode=='duplicate':f['signals'].append(copy.deepcopy(s))
                if mode=='missing':f['signals'].pop(0)
                if mode=='layout':s['last_bit']=3
                if mode=='condition':s['support_condition_key']=1
                if mode=='physical':s['physical_variants'].append(copy.deepcopy(s['physical_variants'][0]))
                if mode=='support':s['data_id_variants'][0]['support_mode']=1
                if mode=='pattern':last['display_pattern_key']=999
                if mode=='pattern-condition':last['display_pattern_variants'][0]['exception_id']=1
                if mode=='pattern-duplicate':last['display_pattern_variants']*=2
                with self.assertRaises(ValueError):export(f)
